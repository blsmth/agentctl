package hooks

import (
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/dispatchplan"
	"github.com/blsmth/agentctl/internal/remoteapproval"
)

// pythonProbe is a reviewer probing the hook code through a Python heredoc:
// its body mentions dispatches and flags, none of which run as a command.
const pythonProbe = `cd internal/hooks && python3 - <<'EOF'
import re
p='zz_probe_test.go'
s=open(p).read()
old='''// Deny alias definitions'''
new='''
        "aliases[x]='agentctl dispatch -a go-engineer -p hi'\\neval x",
        "agentctl dispatch --model \\Deny alias definitions\\, cat --review-pr 12 -p 'check *.go, cd'",
'''
s=s.replace(old,new)
open(p,'w').write(s)
EOF`

const realDispatch = "agentctl dispatch --agent go-engineer --issue 7 --model opus"

func TestDispatchParsed(t *testing.T) {
	tests := []struct {
		name    string
		command string
		want    bool
	}{
		// Real invocations: fields come from their words, as before.
		{"plain", realDispatch, true},
		{"after cd", "cd /src && " + realDispatch, true},
		{"env prefix", "env FOO=1 " + realDispatch, true},
		{"assignment prefix", "FOO=1 " + realDispatch, true},
		{"xargs", "echo 3 | xargs agentctl dispatch --issue", true},
		{"go run", "go run . dispatch --issue 4", true},
		{"two chained", realDispatch + " && agentctl dispatch --agent qa --prompt hi", true},
		{"after data heredoc mentioning dispatch", "cat > f <<'EOF'\nagentctl dispatch --model evil\nEOF\n" + realDispatch, true},
		{"real then python heredoc", realDispatch + " && " + pythonProbe, true},
		{"after a heredoc on the same line", "python3 - <<'EOF' && " + realDispatch + "\nprint('agentctl dispatch -m x')\nEOF", true},
		{"prompt from a heredoc in a cmd subst", "agentctl dispatch -a x -p \"$(cat <<'EOF'\nhello\nEOF\n)\"", true},
		{"heredoc prompt mentioning dispatch", "agentctl dispatch -a x -p \"$(cat <<'EOF'\nthen agentctl dispatch -m evil\nEOF\n)\"", true},

		// Dispatch text inside a script: gated, but nothing to read.
		{"eval cmd subst heredoc", "eval \"$(cat <<'EOF'\n" + realDispatch + "\nEOF\n)\"", false},
		{"bash -c cmd subst heredoc", "bash -c \"$(cat <<'EOF'\n" + realDispatch + "\nEOF\n)\"", false},
		{"python heredoc", pythonProbe, false},
		{"sh heredoc", "sh <<'EOF'\n" + realDispatch + "\nEOF\n", false},
		{"bash heredoc piped", "cat <<EOF | bash\n" + realDispatch + "\nEOF\n", false},
		{"bash -c", "bash -c '" + realDispatch + "'", false},
		{"eval", "eval '" + realDispatch + "'", false},
		{"quoted cmd subst", `echo "$(` + realDispatch + `)"`, false},
		{"bash here-string", "bash <<< '" + realDispatch + "'", false},
		{"help then bash -c", "agentctl dispatch --help; bash -c '" + realDispatch + "'", false},
		// The gates read the script's words first, so neither is shown.
		{"python heredoc then real", pythonProbe + "\n" + realDispatch, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The gate itself is unchanged: every case still asks.
			if !isAgentctlDispatch(tt.command) {
				t.Fatalf("isAgentctlDispatch = false, want the gate to fire")
			}
			if got := dispatchParsed(tt.command); got != tt.want {
				t.Errorf("dispatchParsed = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestTopLevelText(t *testing.T) {
	tests := []struct {
		name    string
		command string
		want    string
		ok      bool
	}{
		{"no heredoc", "bash -c 'agentctl dispatch'", "bash -c 'agentctl dispatch'", true},
		{"interpreter body cut", "python3 - <<'EOF'\nagentctl dispatch\nEOF\necho hi", "python3 - <<'EOF'\n\necho hi", true},
		{"data body cut", "cat > f <<EOF\nx\nEOF", "cat > f <<EOF\n", true},
		{"unparsable heredoc", "cat <<EOF\n$(", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := topLevelText(tt.command)
			if got != tt.want || ok != tt.ok {
				t.Errorf("topLevelText = %q, %v; want %q, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestDispatchDetails_Unparsed(t *testing.T) {
	f := newDetailsFixture(t, func(string) string { return `{}` })
	real := remoteapproval.Details{
		Project: "agentctl", Dir: dispatchplan.AbbrevHome(f.asking), DirSource: "current dir", AskingProject: "agentctl",
		Agent: "go-engineer", AgentSource: "global", Model: "opus", ModelSource: "flag",
		Mode: "issue #7", Worktree: "worktree", PermissionMode: "auto",
	}
	// The probe's cd comes after the dispatch, but the dir check looks at
	// the whole line, as before.
	realCdLater := remoteapproval.Details{
		DirSource: dirChangedFirst,
		Agent:     "go-engineer", AgentSource: "global", Model: "opus", ModelSource: "flag",
		Mode: "issue #7", Worktree: "worktree", PermissionMode: "auto",
	}
	tests := []struct {
		name    string
		command string
		want    remoteapproval.Details
	}{
		{"python heredoc", pythonProbe, remoteapproval.Details{Unparsed: true}},
		{"bash -c", "bash -c '" + realDispatch + "'", remoteapproval.Details{Unparsed: true}},
		{"real dispatch", realDispatch, real},
		{"heredoc prompt", realDispatch + " -p \"$(cat <<'EOF'\nagentctl dispatch -m evil\nEOF\n)\"", real},
		{"real then python heredoc", realDispatch + " && " + pythonProbe, realCdLater},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveDispatchDetails(config.Load(), tt.command, f.asking, nil)
			if got != tt.want {
				t.Errorf("details =\n %+v\nwant\n %+v", got, tt.want)
			}
		})
	}
}

// The phone and the popup get no field scraped from a script body, only the
// raw command and the unparsed flag; the approval still decides.
func TestDispatchGate_UnparsedShowsOnlyCommand(t *testing.T) {
	f := newDetailsFixture(t, func(string) string { return `{}` })
	isolateContextStore(t)
	t.Setenv("TMUX", "/tmp/fake-tmux-socket")
	t.Setenv("AGENTCTL_SESSION_ID", "sess-unparsed")
	command := pythonProbe
	removeDispatchLockForTest(t, command)
	stubPopupSeams(t, 5*time.Second)
	fs := withFakeServe(t)
	installBlockingRunner(t)

	out := make(chan gateOut, 1)
	go func() {
		a, d, r := dispatchPreviewGate("code-reviewer", command, f.asking)
		out <- gateOut{a, d, r}
	}()
	req := fs.waitRequest()
	if req.Details != (remoteapproval.Details{Unparsed: true}) {
		t.Errorf("request details = %+v, want only Unparsed", req.Details)
	}
	if req.TargetAgent != "" || req.Issue != 0 || req.Prompt != "" {
		t.Errorf("request target, issue, prompt = %q, %d, %q; want none", req.TargetAgent, req.Issue, req.Prompt)
	}
	if req.Command != command {
		t.Errorf("request command = %q, want the raw command", req.Command)
	}
	fs.answer(remoteapproval.Allow)
	if g := waitGate(t, out); !g.approved || !g.decided {
		t.Fatalf("got %+v, want phone approval", g)
	}
}

func TestUnparsedDispatchArgs(t *testing.T) {
	in := DispatchPreviewArgs{
		AgentName: "a", TargetAgent: "t", Issue: 1, ReviewPR: 2, Prompt: "p", PromptKey: "k", Template: "tp",
		Command: "c", Account: "acc", Project: "proj", Kind: PreviewKindDispatch, ContentWidth: 80, VPHeight: 20,
		Details: remoteapproval.Details{Unparsed: true},
	}
	want := DispatchPreviewArgs{AgentName: "a", Command: "c", Kind: PreviewKindDispatch, ContentWidth: 80, VPHeight: 20,
		Details: remoteapproval.Details{Unparsed: true}}
	if got := unparsedDispatchArgs(in); got != want {
		t.Errorf("unparsedDispatchArgs =\n %+v\nwant\n %+v", got, want)
	}
}
