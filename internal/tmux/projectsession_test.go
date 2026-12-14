package tmux

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/registry"
)

// fakeProjectTmux records tmux invocations and answers from canned output.
type fakeProjectTmux struct {
	calls   [][]string
	out     map[string]string // by subcommand
	err     map[string]error  // by subcommand
	sigOuts []string
}

func installFakeProjectTmux(t *testing.T) *fakeProjectTmux {
	t.Helper()
	f := &fakeProjectTmux{out: map[string]string{}, err: map[string]error{}}
	prevRun, prevSig := projectTmux, projectSigPanes
	projectTmux = func(args ...string) (string, error) {
		f.calls = append(f.calls, args)
		return f.out[args[0]], f.err[args[0]]
	}
	projectSigPanes = func(out string) { f.sigOuts = append(f.sigOuts, out) }
	t.Cleanup(func() { projectTmux, projectSigPanes = prevRun, prevSig })
	return f
}

func TestProjectSessionRefusesHubAndViewers(t *testing.T) {
	for _, s := range []string{"", HubSessionName, ViewerSessionName, ViewerSessionName + "-2", MobileViewerSessionPrefix + "abc"} {
		f := installFakeProjectTmux(t)
		if err := KillProjectSession(s); !errors.Is(err, errNotProjectSession) {
			t.Errorf("KillProjectSession(%q) err = %v", s, err)
		}
		if _, err := DetachSessionClients(s); !errors.Is(err, errNotProjectSession) {
			t.Errorf("DetachSessionClients(%q) err = %v", s, err)
		}
		if len(f.calls) != 0 || len(f.sigOuts) != 0 {
			t.Errorf("%q: tmux touched: %v sig=%v", s, f.calls, f.sigOuts)
		}
	}
}

// registerForKill gives session a registry entry in a temp registry dir.
func registerForKill(t *testing.T, session string) {
	t.Helper()
	registry.SetDirForTest(t.TempDir())
	t.Cleanup(func() { registry.SetDirForTest("") })
	if err := registry.Register(registry.Entry{SessionName: session, RuntimeDir: "/p/.agentctl"}); err != nil {
		t.Fatal(err)
	}
}

func TestKillProjectSession(t *testing.T) {
	f := installFakeProjectTmux(t)
	registerForKill(t, "agentctl-proj")
	f.out["list-panes"] = "101\n102"
	f.out["list-sessions"] = strings.Join([]string{
		"agentctl-hub\t",
		"agentctl-proj\tagentctl-proj",
		ViewerSessionName + "\tagentctl-proj",
		MobileViewerSessionPrefix + "x\tagentctl-proj",
		ViewerSessionName + "-2\tagentctl-other",
		"agentctl-other\tagentctl-other",
	}, "\n")
	if err := KillProjectSession("agentctl-proj"); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"list-panes", "-s", "-t", "=agentctl-proj:", "-F", "#{pane_pid}"},
		{"list-sessions", "-F", "#{session_name}\t#{session_group}"},
		{"kill-session", "-t", "=" + ViewerSessionName},
		{"kill-session", "-t", "=" + MobileViewerSessionPrefix + "x"},
		{"kill-session", "-t", "=agentctl-proj"},
	}
	if !reflect.DeepEqual(f.calls, want) {
		t.Errorf("calls:\n got %v\nwant %v", f.calls, want)
	}
	if !reflect.DeepEqual(f.sigOuts, []string{"101\n102"}) {
		t.Errorf("signaled panes %v", f.sigOuts)
	}
	if _, ok := registry.Get("agentctl-proj"); ok {
		t.Error("registry entry survived the kill")
	}
}

func TestKillProjectSessionFailureSignalsNothing(t *testing.T) {
	f := installFakeProjectTmux(t)
	f.out["list-panes"] = "101"
	f.err["kill-session"] = errors.New("can't find session")
	registerForKill(t, "agentctl-proj")
	if err := KillProjectSession("agentctl-proj"); err == nil {
		t.Fatal("want error")
	}
	if len(f.sigOuts) != 0 {
		t.Errorf("signaled after a failed kill: %v", f.sigOuts)
	}
	if _, ok := registry.Get("agentctl-proj"); !ok {
		t.Error("registry entry removed although the kill failed")
	}
}

func TestDetachSessionClients(t *testing.T) {
	t.Run("detaches all", func(t *testing.T) {
		f := installFakeProjectTmux(t)
		f.out["list-clients"] = "/dev/ttys001\n/dev/ttys002\n"
		n, err := DetachSessionClients("agentctl-proj")
		if err != nil || n != 2 {
			t.Fatalf("n=%d err=%v", n, err)
		}
		want := [][]string{
			{"list-clients", "-t", "=agentctl-proj", "-F", "#{client_name}"},
			{"detach-client", "-s", "=agentctl-proj"},
		}
		if !reflect.DeepEqual(f.calls, want) {
			t.Errorf("calls %v", f.calls)
		}
	})
	t.Run("nothing attached", func(t *testing.T) {
		f := installFakeProjectTmux(t)
		n, err := DetachSessionClients("agentctl-proj")
		if err != nil || n != 0 || len(f.calls) != 1 {
			t.Errorf("n=%d err=%v calls=%v", n, err, f.calls)
		}
	})
}

func TestGroupedViewersUngrouped(t *testing.T) {
	if got := groupedViewers("agentctl-proj\t\n"+ViewerSessionName+"\t", "agentctl-proj"); got != nil {
		t.Errorf("ungrouped session has viewers %v", got)
	}
}
