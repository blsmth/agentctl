package dispatch

import (
	"strings"
	"testing"

	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/tmux/launchtest"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// TestLaunchUsesRequestTicketSpec checks a remote dispatch's spec is the one
// it carries, verbatim, even when this machine's store holds another under
// the same key and the agent has cross_context off; and that the controller
// parent reaches the launch facts and windowstate.
func TestLaunchUsesRequestTicketSpec(t *testing.T) {
	const key = "ticket-blsmth__agentctl-529-spec"
	tests := []struct {
		name     string
		cfg      string
		spec     *ctxstore.Entry
		local    bool // no RemoteParent: an ordinary dispatch on this machine
		wantSpec string
	}{
		{name: "carried spec wins over the store", cfg: `{"agents": {"golden": {"cross_context": true}}}`,
			spec: &ctxstore.Entry{Key: key, Content: "SPEC FROM CONTROLLER\n\n- exact `text`"}, wantSpec: "SPEC FROM CONTROLLER\n\n- exact `text`"},
		{name: "carried spec with cross_context off", cfg: `{}`,
			spec: &ctxstore.Entry{Key: key, Content: "SPEC FROM CONTROLLER"}, wantSpec: "SPEC FROM CONTROLLER"},
		{name: "another issue's spec is not injected", cfg: `{}`,
			spec: &ctxstore.Entry{Key: "ticket-blsmth__agentctl-530-spec", Content: "SPEC FROM CONTROLLER"}},
		{name: "remote without a carried spec never reads the store", cfg: `{"agents": {"golden": {"cross_context": true}}}`},
		{name: "local launch still reads the store", cfg: `{"agents": {"golden": {"cross_context": true}}}`, local: true, wantSpec: "SPEC FROM STORE"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			no := false
			env := setupGolden(t, tt.cfg)
			setContextStore(t)
			if err := ctxstore.Set(key, ctxstore.Entry{Content: "SPEC FROM STORE"}); err != nil {
				t.Fatal(err)
			}
			req := Request{
				AgentName: "golden", Mode: ModeDispatch, Ticket: 529, TicketTitle: "T", TicketBody: "B",
				WorkDir: env.Project, UseWorktree: &no, RepoSlug: "blsmth/agentctl", Background: true, Detached: true,
				TicketSpec: tt.spec,
				RemoteParent: &windowstate.RemoteParent{
					ControllerID: "c0ffee", ControllerName: "macbook", Window: "@12", SessionID: "s-1", Agent: "orchestrator",
				},
			}
			if tt.local {
				req.RemoteParent, req.Detached = nil, false
			}
			rec := launchtest.Capture(t)
			p, err := PreviewLaunch(req)
			if err != nil {
				t.Fatalf("PreviewLaunch: %v", err)
			}
			res, err := Launch(req)
			if err != nil {
				t.Fatalf("Launch: %v", err)
			}
			msg := launchedMessage(t, rec.Only())
			if msg != p.Message {
				t.Errorf("preview differs from launch:\n--- preview\n%s\n--- launch\n%s", p.Message, msg)
			}
			if tt.wantSpec != "" && !strings.Contains(msg, tt.wantSpec) {
				t.Errorf("message lacks spec %q:\n%s", tt.wantSpec, msg)
			}
			for _, other := range []string{"SPEC FROM STORE", "SPEC FROM CONTROLLER"} {
				if other != tt.wantSpec && !strings.HasPrefix(tt.wantSpec, other) && strings.Contains(msg, other) {
					t.Errorf("message has %q:\n%s", other, msg)
				}
			}
			const fact = "- Dispatched from macbook by orchestrator @12; there is no SendMessage route back: put your result in your final message (agentctl relays a notice)"
			if tt.local {
				return
			}
			if !strings.Contains(msg, fact) {
				t.Errorf("launch facts lack the remote parent line:\n%s", msg)
			}
			ws, err := windowstate.Read(res.WindowID)
			if err != nil {
				t.Fatal(err)
			}
			if rp := ws.RemoteParent; rp == nil || *rp != *req.RemoteParent {
				t.Errorf("windowstate remote_parent = %+v", rp)
			}
			if ws.SpawnedBy != "" {
				t.Errorf("spawned_by = %q, want none (the controller is not a local window)", ws.SpawnedBy)
			}
		})
	}
}

func TestRemoteParentFact(t *testing.T) {
	tests := []struct {
		rp   windowstate.RemoteParent
		want string
	}{
		{windowstate.RemoteParent{ControllerName: "macbook", Agent: "orch", Window: "@3"}, "- Dispatched from macbook by orch @3;"},
		{windowstate.RemoteParent{ControllerID: "c0ffee"}, "- Dispatched from c0ffee;"},
		{windowstate.RemoteParent{ControllerName: "mac`rm -rf`\x1b[2J", Window: "@3"}, "- Dispatched from macrm -rf[2J by window @3;"},
		{windowstate.RemoteParent{}, "- Dispatched from a paired controller;"},
	}
	for _, tt := range tests {
		if got := remoteParentFact(tt.rp); !strings.HasPrefix(got, tt.want) {
			t.Errorf("remoteParentFact(%+v) = %q, want prefix %q", tt.rp, got, tt.want)
		}
	}
}
