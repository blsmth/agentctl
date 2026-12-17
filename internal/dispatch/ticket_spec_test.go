package dispatch

import (
	"strings"
	"testing"

	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/issueprompt"
	"github.com/blsmth/agentctl/internal/tmux/launchtest"
)

// TestLaunchInjectsRepoScopedSpec checks an issue launch reads only the
// spec keyed by its own repo: never a legacy ticket-<N>-spec, never another
// repo's spec for the same N, and that the preview of each launch carries
// the same message plus the legacy note when that is all there is.
func TestLaunchInjectsRepoScopedSpec(t *testing.T) {
	const legacy, agentctlKey, apppackKey = "ticket-275-spec", "ticket-blsmth__agentctl-275-spec", "ticket-apppackio__apppack-backend-275-spec"
	tests := []struct {
		name     string
		keys     []string
		repo     string
		wantSpec string // the key injected, "" for none
		wantNote string
	}{
		{"scoped and legacy", []string{legacy, agentctlKey}, "blsmth/agentctl", agentctlKey, ""},
		{"legacy only", []string{legacy}, "blsmth/agentctl", "",
			"legacy ticket-275-spec not injected (not repo-scoped); re-set it as " + agentctlKey},
		{"same N, this repo", []string{agentctlKey, apppackKey}, "blsmth/agentctl", agentctlKey, ""},
		{"same N, other repo", []string{agentctlKey, apppackKey}, "apppackio/apppack-backend", apppackKey, ""},
		{"repo slug casing", []string{agentctlKey}, "Blsmth/AgentCtl", agentctlKey, ""},
		{"other repo's spec only", []string{apppackKey}, "blsmth/agentctl", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			no := false
			env := setupGolden(t, `{"agents": {"golden": {"cross_context": true}}}`)
			setContextStore(t)
			for _, k := range tt.keys {
				if err := ctxstore.Set(k, ctxstore.Entry{Content: "SPEC FOR " + k}); err != nil {
					t.Fatal(err)
				}
			}
			req := Request{
				AgentName: "golden", Mode: ModeDispatch, Ticket: 275, TicketTitle: "T", TicketBody: "B",
				WorkDir: env.Project, UseWorktree: &no, RepoSlug: tt.repo, Background: true,
			}
			rec := launchtest.Capture(t)
			p, err := PreviewLaunch(req)
			if err != nil {
				t.Fatalf("PreviewLaunch: %v", err)
			}
			if _, err := Launch(req); err != nil {
				t.Fatalf("Launch: %v", err)
			}
			msg := launchedMessage(t, rec.Only())
			if msg != p.Message {
				t.Errorf("preview message differs from the launch's:\n--- preview\n%s\n--- launch\n%s", p.Message, msg)
			}
			if p.SpecNote != tt.wantNote {
				t.Errorf("SpecNote = %q, want %q", p.SpecNote, tt.wantNote)
			}
			if strings.Contains(msg, "note:") {
				t.Errorf("the launch carries a preview note:\n%s", msg)
			}
			for _, k := range tt.keys {
				if got := strings.Contains(msg, "SPEC FOR "+k); got != (k == tt.wantSpec) {
					t.Errorf("message has %s = %v, want %v:\n%s", k, got, k == tt.wantSpec, msg)
				}
			}
			// The popup composes the same text (issueprompt.Task over the
			// same lookup); the launch's task block must contain it.
			l, err := ctxstore.LookupTicketSpec(tt.repo, 275)
			if err != nil {
				t.Fatal(err)
			}
			var specs []ctxstore.Entry
			if l.Found {
				specs = []ctxstore.Entry{l.Entry}
			}
			if want := issueprompt.Task(275, "T", "B", specs); !strings.Contains(msg, want) {
				t.Errorf("launch message lacks the popup's task text:\n%s\n--- want\n%s", msg, want)
			}
		})
	}
}

func TestIsTicketSpec(t *testing.T) {
	tests := []struct {
		key    string
		repo   string
		ticket int
		want   bool
	}{
		{"ticket-o__r-5-spec", "o/r", 5, true},
		{"ticket-o__r-5-spec", "O/R", 5, true},
		{"ticket-o__r-5-spec", "o/r", 6, false},
		{"ticket-o__r-5-spec", "o/other", 5, false},
		{"ticket-o__r-5-spec", "", 5, false},
		{"ticket-5-spec", "o/r", 5, false},
		{"ticket-o__r-5-spec", "o/r", 0, false},
	}
	for _, tt := range tests {
		if got := isTicketSpec(tt.key, tt.repo, tt.ticket); got != tt.want {
			t.Errorf("isTicketSpec(%q, %q, %d) = %v, want %v", tt.key, tt.repo, tt.ticket, got, tt.want)
		}
	}
}

func TestScopeTicketSpecKey(t *testing.T) {
	pre := preambleFor(RoleOrchestrator)
	if !strings.Contains(pre, ticketSpecKeyLine) {
		t.Fatalf("orchestrator preamble lacks the ticket spec key line:\n%s", pre)
	}
	got := scopeTicketSpecKey(pre, "Blsmth/AgentCtl", false)
	if !strings.Contains(got, "of this repo (blsmth/agentctl): `ticket-blsmth__agentctl-<N>-spec`") {
		t.Errorf("scoped preamble lacks the concrete key:\n%s", got)
	}
	if strings.Contains(got, ticketSpecKeyLine) {
		t.Error("generic key line left in place")
	}
	if scopeTicketSpecKey(pre, "", false) != pre {
		t.Error("a launch without a repo changed the preamble")
	}
}
