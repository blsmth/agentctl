package hooks

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

// stubHostPopup replaces the client list, client size, popup runner and
// closer for a ShowApprovalPopup test. run is the fake popup; it may write
// a verdict to popupResultPath(argsFile).
func stubHostPopup(t *testing.T, clients []tmuxClient, run func(argsFile string) error) (calls *int) {
	t.Helper()
	origList, origDims, origRun, origClose := listClients, clientDimensions, dispatchPopupRunner, popupCloser
	t.Cleanup(func() {
		listClients, clientDimensions, dispatchPopupRunner, popupCloser = origList, origDims, origRun, origClose
	})
	listClients = func() []tmuxClient { return clients }
	clientDimensions = func() (int, int, bool) { return 200, 60, true }
	popupCloser = func(string) error { return nil }
	calls = new(int)
	dispatchPopupRunner = func(_ context.Context, _ string, _, _ int, argsFile string) error {
		*calls++
		return run(argsFile)
	}
	return calls
}

var laptopClient = []tmuxClient{{Name: "/dev/ttys001", WindowID: "@1", Activity: 100, Session: "agentctl-proj"}}

func hostArgs() DispatchPreviewArgs {
	return DispatchPreviewArgs{AgentName: "lead (homelab:@4)", Command: "make deploy", Kind: PreviewKindBash}
}

func TestShowApprovalPopup(t *testing.T) {
	exit1 := func(string) error { return exec.Command("sh", "-c", "exit 1").Run() }
	for _, tc := range []struct {
		name                      string
		clients                   []tmuxClient
		run                       func(argsFile string) error
		wantApproved, wantDecided bool
		wantRuns                  int
	}{
		{"allow recorded", laptopClient, func(f string) error { return WritePopupResult(popupResultPath(f), "allow") }, true, true, 1},
		{"deny recorded", laptopClient, func(f string) error { return WritePopupResult(popupResultPath(f), "deny") }, false, true, 1},
		// tmux exits 1 for "can't find client" and "no server running": no
		// human answered, so nothing may be posted to the host.
		{"tmux exit 1 without a verdict", laptopClient, exit1, false, false, 1},
		{"no laptop client", nil, func(f string) error { return WritePopupResult(popupResultPath(f), "allow") }, false, false, 0},
		{"only a control-mode client", []tmuxClient{{Name: "cc", Flags: "control-mode", Session: "agentctl-proj"}}, func(f string) error { return WritePopupResult(popupResultPath(f), "allow") }, false, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := stubHostPopup(t, tc.clients, tc.run)
			approved, decided := ShowApprovalPopup(t.Context(), hostArgs(), time.Now().Add(time.Minute))
			if approved != tc.wantApproved || decided != tc.wantDecided {
				t.Fatalf("ShowApprovalPopup = (%v, %v), want (%v, %v)", approved, decided, tc.wantApproved, tc.wantDecided)
			}
			if *calls != tc.wantRuns {
				t.Fatalf("popup ran %d times, want %d", *calls, tc.wantRuns)
			}
		})
	}
}

// A cancelled context (the host resolved the approval elsewhere) is no
// answer, and the open popup is closed.
func TestShowApprovalPopupCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	stubHostPopup(t, laptopClient, func(string) error {
		cancel()
		return context.Canceled
	})
	closed := ""
	popupCloser = func(c string) error { closed = c; return nil }
	if approved, decided := ShowApprovalPopup(ctx, hostArgs(), time.Now().Add(time.Minute)); approved || decided {
		t.Fatalf("ShowApprovalPopup = (%v, %v) after cancel", approved, decided)
	}
	if closed != "/dev/ttys001" {
		t.Fatalf("popup closed on %q", closed)
	}
}
