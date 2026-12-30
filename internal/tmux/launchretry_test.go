package tmux

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/launchwatch"
	"github.com/blsmth/agentctl/internal/panestate"
	"github.com/blsmth/agentctl/internal/shellquote"
)

func TestLaunchRetryFor(t *testing.T) {
	q := shellquote.Quote
	tests := []struct {
		name  string
		cmd   string
		agent string
		want  bool
	}{
		{"claude dispatch", "claude --agent 'go-engineer' -n 'x' --session-id 'u' 'do it; $(now) `x`'", "go-engineer", true},
		{"bare claude", "claude --agent 'go-engineer'", "go-engineer", true},
		{"quote in prompt", "claude --agent 'go-engineer' " + q("don't stop"), "go-engineer", true},
		{"quote in agent name", "claude --agent " + q("o'neil") + " -n x", "o'neil", true},
		{"restore resume or fresh", "claude --agent 'a' --resume 's' || claude --agent 'a'", "a", true},
		{"improve reads then removes a prompt file", `claude --agent 'a' "$(cat '/t/p')"; rm -f '/t/p'`, "a", false},
		{"other agent", "claude --agent 'go-engineer-2'", "go-engineer", false},
		{"agent name prefix", "claude --agent 'go-engineer'x", "go-engineer", false},
		{"no agent name", "claude --agent ''", "", false},
		{"pi", "pi --session-id 'u' -n 'x'", "go-engineer", false},
		{"pipe", "claude --agent 'a' | tee x", "a", false},
		{"background", "claude --agent 'a' & true", "a", false},
		{"unterminated quote", "claude --agent 'a' 'oops", "a", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := launchRetryFor(tt.cmd, tt.agent)
			if r.enabled() != tt.want {
				t.Fatalf("launchRetryFor(%q, %q) = %+v, want enabled=%v", tt.cmd, tt.agent, r, tt.want)
			}
			if tt.want && (r.agent != tt.agent || r.max != launchAgentRetries || r.pause != launchAgentRetryPause) {
				t.Errorf("launchRetryFor = %+v", r)
			}
		})
	}
}

// retryStub writes a stub agent program into dir: attempt n (counted in
// dir/count) prints dir/msg to stderr and exits 1 while n <= fails, then
// runs final.
func retryStub(t *testing.T, dir string, fails int, msg, final string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "msg"), []byte(msg), 0o600); err != nil {
		t.Fatal(err)
	}
	stub := fmt.Sprintf(`d=%s
n=$(cat "$d/count" 2>/dev/null || echo 0)
n=$((n + 1))
echo "$n" > "$d/count"
if [ "$n" -le %d ]; then cat "$d/msg" >&2; exit 1; fi
%s
`, shellquote.Quote(dir), fails, final)
	p := filepath.Join(dir, "stub.sh")
	if err := os.WriteFile(p, []byte(stub), 0o600); err != nil {
		t.Fatal(err)
	}
	return "sh " + shellquote.Quote(p)
}

// notFoundMsg is Claude Code's error for name, red as it prints it.
func notFoundMsg(name string) string {
	return "\033[31m--agent '" + name + "' not found. Available agents: auditor, brandon, claude\033[39m\n"
}

func countLines(s, sub string) int {
	n := 0
	for l := range strings.SplitSeq(s, "\n") {
		if strings.Contains(l, sub) {
			n++
		}
	}
	return n
}

type retryRun struct {
	attempts  int
	log       string
	out       string // the launch's .out file at the failure screen ("" on success)
	outcome   launchwatch.Outcome
	outcomeOK bool
	screen    string
}

// runRetryScript runs a launch script for shellCmd with retry under
// /bin/sh. When the command finally fails it reads the launch's output
// file while the script waits on "Press Enter to close...".
func runRetryScript(t *testing.T, sh, dir, shellCmd string, retry launchRetry) retryRun {
	t.Helper()
	launchLog := launchLogPath(dir, "w")
	if err := writeLaunchLogHeader(launchLog, dir, shellCmd); err != nil {
		t.Fatal(err)
	}
	script, _, err := writeLaunchScript(dir, shellCmd, launchLog, "", retry)
	if err != nil {
		t.Fatal(err)
	}
	outPath := launchOutPath(script)

	cmd := exec.Command(sh, script)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var r retryRun
	var screen strings.Builder
	buf := make([]byte, 4096)
	for !strings.Contains(screen.String(), "Press Enter to close...") {
		n, rerr := stdout.Read(buf)
		screen.Write(buf[:n])
		if rerr != nil {
			break // the script ended: the command succeeded
		}
	}
	r.screen = screen.String()
	if strings.Contains(r.screen, "Press Enter to close...") {
		data, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatalf("reading %s at the failure screen: %v", outPath, err)
		}
		r.out = string(data)
		r.outcome, r.outcomeOK = launchwatch.ReadOutcome(outPath)
		if _, err := stdin.Write([]byte("\n")); err != nil {
			t.Fatal(err)
		}
	}
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("script failed: %v\n%s", err, r.screen)
	}
	logData, err := os.ReadFile(launchLog)
	if err != nil {
		t.Fatal(err)
	}
	r.log = string(logData)
	if c, err := os.ReadFile(filepath.Join(dir, "count")); err == nil {
		fmt.Sscanf(string(c), "%d", &r.attempts)
	}
	for _, p := range []string{script, outPath} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s left behind (err = %v)", p, err)
		}
	}
	return r
}

// retryCase is one TestLaunchScriptRetriesAgentNotFound case.
type retryCase struct {
	name         string
	agent        string
	fails        int
	msg          string
	final        string
	wantAttempts int
	wantRetries  int
	wantExit     string // "" when the launch succeeds
	wantError    string
}

// TestLaunchScriptRetriesAgentNotFound runs the launch script with a stub
// that fails with Claude Code's not-found error a number of times: it is
// retried at most twice, each retry is logged, and the launch reports one
// outcome, the last attempt's.
func TestLaunchScriptRetriesAgentNotFound(t *testing.T) {
	tests := []retryCase{
		{"succeeds after one retry", "go-engineer", 1, notFoundMsg("go-engineer"), "exit 0", 2, 1, "", ""},
		{"succeeds after two retries", "go-engineer", 2, notFoundMsg("go-engineer"), "exit 0", 3, 2, "", ""},
		{
			"always missing stops after two retries", "go-engineer", 99, notFoundMsg("go-engineer"), "exit 0", 3, 2, "1",
			"--agent 'go-engineer' not found. Available agents: auditor, brandon, claude",
		},
		{"other failure is not retried", "go-engineer", 1, "Error: boom\n", "exit 0", 1, 0, "1", "Error: boom"},
		{
			"retry then other failure reports only the last attempt", "go-engineer", 1, notFoundMsg("go-engineer"),
			`echo "Error: rate limited" >&2; exit 2`, 2, 1, "2", "Error: rate limited",
		},
		{"metacharacters in the name match literally", "a.b*[x]'q", 1, notFoundMsg("a.b*[x]'q"), "exit 0", 2, 1, "", ""},
		{"name is not a pattern", "a.b*", 1, notFoundMsg("aXb"), "exit 0", 1, 0, "1", "--agent 'aXb' not found. Available agents: auditor, brandon, claude"},
		{"another agent's not-found is not retried", "go-engineer", 1, notFoundMsg("go"), "exit 0", 1, 0, "1", "--agent 'go' not found. Available agents: auditor, brandon, claude"},
	}
	// /bin/sh, plus dash (Linux's /bin/sh) when installed.
	shells := []string{"/bin/sh"}
	if p, err := exec.LookPath("dash"); err == nil {
		shells = append(shells, p)
	}
	for _, sh := range shells {
		for _, tt := range tests {
			t.Run(filepath.Base(sh)+"/"+tt.name, func(t *testing.T) { testLaunchRetryCase(t, sh, tt) })
		}
	}
}

func testLaunchRetryCase(t *testing.T, sh string, tt retryCase) {
	t.Helper()
	const retryLine = "(agent scan timed out?), retrying"
	dir := filepath.Join(t.TempDir(), "it's a dir")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	shellCmd := retryStub(t, dir, tt.fails, tt.msg, tt.final)
	r := runRetryScript(t, sh, dir, shellCmd, launchRetry{agent: tt.agent, max: launchAgentRetries, pause: 0})

	if r.attempts != tt.wantAttempts {
		t.Errorf("attempts = %d, want %d", r.attempts, tt.wantAttempts)
	}
	if got := countLines(r.log, retryLine); got != tt.wantRetries {
		t.Errorf("retry lines = %d, want %d:\n%s", got, tt.wantRetries, r.log)
	}
	for i := 1; i <= tt.wantRetries; i++ {
		want := fmt.Sprintf("Claude Code did not find agent %s %s (%d/2)", tt.agent, retryLine, i)
		if !strings.Contains(r.log, want) {
			t.Errorf("launch log missing %q:\n%s", want, r.log)
		}
	}
	if got := countLines(r.log, "] Exit code: "); got != 1 {
		t.Errorf("launch log has %d exit-code lines, want 1:\n%s", got, r.log)
	}
	// Every attempt's stderr stays in the (append-only) launch log.
	if got := countLines(r.log, strings.TrimSpace(panestate.StripANSI(tt.msg))); got != min(tt.fails, tt.wantAttempts) {
		t.Errorf("launch log has %d copies of the error, want %d:\n%s", got, min(tt.fails, tt.wantAttempts), r.log)
	}

	if tt.wantExit == "" {
		if !strings.Contains(r.log, "Exit code: 0") || strings.Contains(r.screen, "Launch failed") {
			t.Errorf("launch did not succeed:\nlog:\n%s\nscreen:\n%s", r.log, r.screen)
		}
		return
	}
	if got := countLines(r.out, "] Exit code: "); got != 1 {
		t.Errorf(".out has %d exit-code lines, want 1:\n%s", got, r.out)
	}
	if !r.outcomeOK || r.outcome.ExitCode != tt.wantExit || r.outcome.ErrorLine != tt.wantError {
		t.Errorf("outcome = %+v ok=%v, want exit %s error %q\n.out:\n%s", r.outcome, r.outcomeOK, tt.wantExit, tt.wantError, r.out)
	}
	f, dead := panestate.LaunchFailed(r.screen)
	if !dead || f.ExitCode != tt.wantExit || f.ErrorLine != tt.wantError {
		t.Errorf("failure screen = %+v dead=%v\n%s", f, dead, r.screen)
	}
}

// TestLaunchScriptNoRetryWhenDisabled: the zero launchRetry never retries,
// even on the not-found error.
func TestLaunchScriptNoRetryWhenDisabled(t *testing.T) {
	dir := t.TempDir()
	shellCmd := retryStub(t, dir, 1, notFoundMsg("go-engineer"), "exit 0")
	r := runRetryScript(t, "/bin/sh", dir, shellCmd, launchRetry{})
	if r.attempts != 1 || r.outcome.ExitCode != "1" || strings.Contains(r.log, "retrying") {
		t.Errorf("attempts=%d outcome=%+v log:\n%s", r.attempts, r.outcome, r.log)
	}
}
