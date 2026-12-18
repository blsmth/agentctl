package hooks

import (
	"context"
	"errors"
	"testing"

	"github.com/blsmth/agentctl/internal/config"
	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/remoteapproval"
)

// gateDetails runs dispatchPreviewGate for command with the issue fetch
// stubbed and returns the details the popup was given and the gh call count.
func gateDetails(t *testing.T, f detailsFixture, command string, fetch func(context.Context) ([]byte, error)) (remoteapproval.Details, int) {
	t.Helper()
	t.Setenv("TMUX", "/tmp/fake-tmux-socket")
	t.Setenv("AGENTCTL_SESSION_ID", "sess-issue-agent")
	removeDispatchLockForTest(t, command)
	calls := stubGhIssue(t, fetch)
	stubTicketSpec(t, ctxstore.Entry{})
	var args DispatchPreviewArgs
	withFakeDispatchPopupRunner(t, func(_, _ int, argsFile string) error {
		args = readPopupArgs(t, argsFile)
		return nil
	})
	approved, decided, deny := dispatchPreviewGate("orch", command, f.asking)
	if !approved || !decided || deny != "" {
		t.Fatalf("gate = (%v, %v, %q)", approved, decided, deny)
	}
	return args.Details, len(*calls)
}

func TestDispatchPreviewGate_IssueAgentFromLabels(t *testing.T) {
	f := newDetailsFixture(t, func(string) string {
		return `{"agents":{"python-engineer":{"model":"haiku","harness":"codex","permission_mode":"plan"},` +
			`"go-engineer":{"model":"opus"}}}`
	})
	ok := func(labels ...string) func(context.Context) ([]byte, error) {
		return func(context.Context) ([]byte, error) { return issueJSON(t, "T", "B", "OPEN", labels...), nil }
	}

	t.Run("inferred agent with its model and harness", func(t *testing.T) {
		d, calls := gateDetails(t, f, "agentctl dispatch --issue 5", ok("python"))
		if d.Agent != "python-engineer" || d.AgentSource != "issue labels" || d.Model != "haiku" || d.Harness != "codex" {
			t.Errorf("details = %+v", d)
		}
		if d.PermissionMode != "plan" {
			t.Errorf("codex keeps the agent config mode, got %q", d.PermissionMode)
		}
		if calls != 1 {
			t.Errorf("gh calls = %d, want 1", calls)
		}
	})
	t.Run("explicit agent wins", func(t *testing.T) {
		d, _ := gateDetails(t, f, "agentctl dispatch --issue 5 --agent go-engineer", ok("python"))
		if d.Agent != "go-engineer" || d.Model != "opus" || d.Harness != "" {
			t.Errorf("details = %+v", d)
		}
	})
	t.Run("default agent label unchanged", func(t *testing.T) {
		d, _ := gateDetails(t, f, "agentctl dispatch --issue 5", ok("bug"))
		if d.Agent != "go-engineer" || d.AgentSource != "issue labels" || d.Model != "opus" || d.PermissionMode != "auto" {
			t.Errorf("details = %+v", d)
		}
	})
	t.Run("fetch failure says unknown", func(t *testing.T) {
		d, calls := gateDetails(t, f, "agentctl dispatch --issue 5", func(context.Context) ([]byte, error) {
			return nil, errors.New("offline")
		})
		if d.Agent != agentUnknownText || d.Model != "" || d.PermissionMode != "" || d.Harness != "" || d.Account != "" {
			t.Errorf("details = %+v", d)
		}
		if d.Issue == nil || d.Issue.Unavailable == "" || calls != 1 {
			t.Errorf("issue %+v calls %d", d.Issue, calls)
		}
	})
	t.Run("fetch failure keeps explicit flags", func(t *testing.T) {
		d, _ := gateDetails(t, f, "agentctl dispatch --issue 5 --harness pi", func(context.Context) ([]byte, error) {
			return nil, errors.New("offline")
		})
		if d.Agent != agentUnknownText || d.Harness != "pi" {
			t.Errorf("details = %+v", d)
		}
	})
}

func TestResolveDispatchDetails_CodexIgnoredNotes(t *testing.T) {
	for _, withAccounts := range []bool{false, true} {
		cfg := `{"agents":{"x":{"backend":"local"}},"backends":{"local":{"kind":"ollama","base_url":"http://127.0.0.1:11434","model":"q"}}}`
		if withAccounts {
			cfg = `{"accounts":{"ll":{"dir":"/tmp/ll"}},"agents":{"x":{"backend":"local"}},"backends":{"local":{"kind":"ollama","base_url":"http://127.0.0.1:11434","model":"q"}}}`
		}
		f := newDetailsFixture(t, func(string) string { return cfg })
		tests := []struct {
			name, command, account, backend string
		}{
			{"account flag", "agentctl dispatch --agent x --harness codex --account ll --prompt p", "ll (not supported by codex, the dispatch will fail)", "local (not supported by codex, ignored)"},
			{"agent config backend is ignored", "agentctl dispatch --agent x --harness codex --prompt p", "", "local (not supported by codex, ignored)"},
			{"backend flag fails", "agentctl dispatch --agent go-engineer --harness codex --backend other --prompt p", "", "other (not supported by codex, the dispatch will fail)"},
			{"backend flag overrides config", "agentctl dispatch --agent x --harness codex --backend other --prompt p", "", "other (not supported by codex, the dispatch will fail)"},
			{"claude unchanged", "agentctl dispatch --agent go-engineer --prompt p", "", ""},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				d := resolveDispatchDetails(config.Load(), tt.command, f.asking, nil)
				if d.Account != tt.account || d.Backend != tt.backend {
					t.Errorf("account %q backend %q, want %q %q", d.Account, d.Backend, tt.account, tt.backend)
				}
			})
		}
	}
}
