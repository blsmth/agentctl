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
// call) and reclaim a worktree. The payload goes along in the environment.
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
