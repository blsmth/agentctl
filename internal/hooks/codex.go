package hooks

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/detach"
	"github.com/blsmth/agentctl/internal/harness"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/windowstate"
	"github.com/blsmth/agentctl/internal/winname"
	"mvdan.cc/sh/v3/syntax"
)

// GlobalHookNoop reports whether a hook invoked for harnessName must do
// nothing because this process is not in a window of that harness. Codex
// hooks live in the global $CODEX_HOME/hooks.json and so fire for every
// Codex session on the machine, including the user's own: only a window
// agentctl launched on Codex (AGENTCTL_HARNESS=codex) acts on them.
func GlobalHookNoop(harnessName string, getenv func(string) string) bool {
	return strings.EqualFold(harnessName, harness.Codex) && getenv(harness.EnvHarness) != harness.Codex
}

// Env vars a detached hook re-run reads its payload from.
const (
	envHookDetached = "AGENTCTL_HOOK_DETACHED"
	envHookPayload  = "AGENTCTL_HOOK_PAYLOAD"
)

// detachHookFn starts the detached re-run of a hook. A seam for tests.
var detachHookFn = func(args, env []string) error { return detach.StartSelf(args, env) }

// detachCodexHook hands a Codex hook whose work outlasts Codex's timeout to
// a detached copy of this process and returns at once. Codex gives
// SessionEnd at most 3 seconds and runs it synchronously, while
// hook-session-end may write the session sidecar, a work journal (an LLM
// call) and reclaim a worktree. hook-title has no time limit to beat but
// must not make Codex wait on its LLM request, as Codex runs every hook
// synchronously. The payload goes along in the environment.
// It reports whether the hook was handed off; when it was not (already the
// detached copy, another harness, or the spawn failed) the caller runs the
// handler itself.
func detachCodexHook(subcmd string) bool {
	if active.Name() != harness.Codex || os.Getenv(envHookDetached) == "1" {
		return false
	}
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		logging.Log("%s: reading stdin: %v", subcmd, err)
		return true
	}
	env := append(os.Environ(), envHookDetached+"=1", envHookPayload+"="+string(raw))
	if err := detachHookFn([]string{subcmd, "--harness", harness.Codex}, env); err != nil {
		logging.Warn("%s: detaching: %v; running inline", subcmd, err)
		stdinOverride = raw
		return false
	}
	return true
}

// stdinOverride, when set, is read by readHookInput instead of stdin (a
// hook whose detach failed after stdin was consumed).
var stdinOverride []byte

// hookStdin returns the hook payload: the detached copy's from its
// environment, else stdin.
func hookStdin() ([]byte, error) {
	if stdinOverride != nil {
		return stdinOverride, nil
	}
	if os.Getenv(envHookDetached) == "1" {
		if p, ok := os.LookupEnv(envHookPayload); ok {
			return []byte(p), nil
		}
	}
	return io.ReadAll(os.Stdin)
}

// Interrupt is called by Codex's Interrupt hook: the user pressed Esc during
// a turn. Codex fires no Stop for an interrupted turn, so this is what takes
// the window from working (or blocked) back to idle. Nothing is sent: the
// user is at the keyboard.
func Interrupt() {
	if !guardAgentctl() {
		return
	}
	drainStdin()
	windowID := resolveHookWindowID()
	if windowID == "" {
		logging.Log("hook-interrupt: cannot determine window ID, skipping")
		return
	}
	var change string
	if err := winname.Update(windowID, func(ws *windowstate.WindowState) {
		change = stateChange(ws.State, "idle")
		ws.State = "idle"
		ws.BlockedSince = time.Time{}
	}); err != nil {
		logUpdateErr("hook-interrupt", err)
		return
	}
	logging.Log("hook-interrupt: window=%s %s", windowID, change)
}

// applyPatchTargets returns the absolute paths a Codex apply_patch call
// writes: every Add, Update and Delete target and every Move-to destination,
// resolved against cwd.
func applyPatchTargets(toolInput json.RawMessage, cwd string) []string {
	var in struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(toolInput, &in) != nil {
		return nil
	}
	var out []string
	for line := range strings.SplitSeq(in.Command, "\n") {
		line = strings.TrimSpace(line)
		for _, pre := range []string{"*** Add File:", "*** Update File:", "*** Delete File:", "*** Move to:"} {
			p, ok := strings.CutPrefix(line, pre)
			if !ok {
				continue
			}
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if !filepath.IsAbs(p) && !strings.HasPrefix(p, "~") {
				p = filepath.Join(cwd, p)
			}
			out = append(out, p)
		}
	}
	return out
}

// editTarget is a tamper rule's verdict on one file write.
type editTarget struct{ path, what, reason string }

// protectedEditTarget runs the Edit/Write tamper rules on one tool call and
// returns the first protected path it would write.
func protectedEditTarget(toolName string, toolInput json.RawMessage) (editTarget, bool) {
	if p := cronEditTarget(toolName, toolInput); p != "" {
		return editTarget{p, "cron schedule or state", cronEditDenyReason(p)}, true
	}
	if p := artifactsEditTarget(toolName, toolInput); p != "" {
		return editTarget{p, "artifact store", artifactsEditDenyReason(p)}, true
	}
	if p := templateEditTarget(toolName, toolInput); p != "" {
		return editTarget{p, "prompt template", templateEditDenyReason(p)}, true
	}
	if p := approvalEditTarget(toolName, toolInput); p != "" {
		return editTarget{p, "dispatch approval record", approvalEditDenyReason(p)}, true
	}
	if p := serveEditTarget(toolName, toolInput); p != "" {
		return editTarget{p, "agentctl serve state", serveEditDenyReason(p)}, true
	}
	if p := historyEditTarget(toolName, toolInput); p != "" {
		return editTarget{p, "agent history store", historyEditDenyReason(p)}, true
	}
	if p := globalConfigEditTarget(toolName, toolInput); p != "" {
		return editTarget{p, "dispatch_approval change in", configTamperReason}, true
	}
	return editTarget{}, false
}

// protectedPatchTarget runs the tamper rules on each file a Codex
// apply_patch writes. Each path is checked as a NotebookEdit of it: the
// rules that look only at the path match it the same way, and the global
// config rule, which cannot compute a patched result, denies any patch of
// that file (as it does a notebook edit).
func protectedPatchTarget(toolInput json.RawMessage, cwd string) (editTarget, bool) {
	for _, p := range applyPatchTargets(toolInput, cwd) {
		in, err := json.Marshal(map[string]string{"file_path": p, "notebook_path": p})
		if err != nil {
			continue
		}
		if t, ok := protectedEditTarget("NotebookEdit", in); ok {
			return t, true
		}
	}
	return editTarget{}, false
}

// interactivePrograms are shells and REPLs that, started with no script,
// read commands from stdin.
var interactivePrograms = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "csh": true, "tcsh": true,
	"python": true, "python3": true, "ipython": true, "node": true, "deno": true, "bun": true,
	"ruby": true, "irb": true, "perl": true, "php": true, "lua": true, "tclsh": true, "R": true,
	"ghci": true, "julia": true, "sqlite3": true, "psql": true, "mysql": true,
}

// commandWrappers run their argument as the command (after their own
// options or VAR=value words).
var commandWrappers = map[string]bool{
	"exec": true, "command": true, "builtin": true, "env": true, "nohup": true, "nice": true,
	"sudo": true, "time": true, "stdbuf": true, "setsid": true,
}

// interactiveSessionReason is the deny reason for a bare shell or REPL.
const interactiveSessionReason = "\U0001F6D1 BLOCKED: starting an interactive shell or REPL (no script, no -c) is not allowed in agentctl Codex windows: " +
	"commands typed into it with write_stdin would skip agentctl's checks. Run each command directly instead " +
	"(`ls`, `go test ./...`), or pass the code as an argument (`bash -c '...'`, `python3 script.py`)."

// startsInteractiveSession reports whether command starts a shell or REPL
// that would read its commands from the exec session's stdin: a bare
// `bash`, `python3 -i`, `env FOO=1 zsh -l`, `sh -s`, `python3 -`. A
// program given a script, code or a version/help flag, or whose stdin is
// a pipe, a redirect or a here-doc, reads nothing from the session.
//
// Codex sessions run with TTY exec sessions off (harness codexNoTTY),
// which closes a session's stdin, so this is defense in depth should a
// Codex version reopen it. An unparseable command is left to the other
// checks.
func startsInteractiveSession(command string) bool {
	f, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return false
	}
	piped := map[*syntax.Stmt]bool{}
	syntax.Walk(f, func(n syntax.Node) bool {
		if b, ok := n.(*syntax.BinaryCmd); ok && (b.Op == syntax.Pipe || b.Op == syntax.PipeAll) {
			piped[b.Y] = true
		}
		return true
	})
	found := false
	syntax.Walk(f, func(n syntax.Node) bool {
		st, ok := n.(*syntax.Stmt)
		if !ok || found || piped[st] || stdinRedirected(st) {
			return !found
		}
		if call, ok := st.Cmd.(*syntax.CallExpr); ok && interactiveCall(call) {
			found = true
		}
		return !found
	})
	return found
}

// stdinRedirected reports whether st reads stdin from a file or here-doc.
func stdinRedirected(st *syntax.Stmt) bool {
	for _, r := range st.Redirs {
		switch r.Op {
		case syntax.RdrIn, syntax.RdrInOut, syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
			if r.N == nil || r.N.Value == "0" {
				return true
			}
		}
	}
	return false
}

// interactiveCall reports whether call runs an interactive program with
// only option arguments.
func interactiveCall(call *syntax.CallExpr) bool {
	var words []string
	for _, w := range call.Args {
		words = append(words, wordText(w))
	}
	// Skip wrappers, their options and VAR=value words.
	for len(words) > 0 {
		w := words[0]
		switch {
		case commandWrappers[filepath.Base(w)], strings.HasPrefix(w, "-"), isAssignmentWord(w), isDigits(w):
			words = words[1:]
			continue
		}
		break
	}
	if len(words) == 0 || !interactivePrograms[filepath.Base(words[0])] {
		return false
	}
	for _, a := range words[1:] {
		switch a {
		case "--version", "-V", "-v", "--help", "-h":
			return false
		}
		if a == "-" {
			continue // read the program from stdin
		}
		if !strings.HasPrefix(a, "-") {
			return false // a script or an option's value: not stdin
		}
		switch a {
		case "-c", "-e", "-m", "-E", "--command", "--eval", "-r", "--run", "--test":
			return false // code (or a test run) given on the command line
		}
	}
	return true
}

// isAssignmentWord reports whether w is a NAME=value word.
func isAssignmentWord(w string) bool {
	name, _, ok := strings.Cut(w, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func isDigits(w string) bool {
	if w == "" {
		return false
	}
	for _, r := range w {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
