package harness

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/blsmth/agentctl/internal/codexhome"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/logstream"
	"github.com/blsmth/agentctl/internal/panestate"
	"github.com/blsmth/agentctl/internal/selfpath"
	"github.com/blsmth/agentctl/internal/shellquote"
)

// codexHarness is OpenAI's Codex CLI (codex 0.178+). Its hooks are
// Claude-shaped JSON on stdin, configured globally in $CODEX_HOME/hooks.json
// and run only once trusted in $CODEX_HOME/config.toml; agentctl writes both
// before every launch (internal/codexhome) and its hook commands do nothing
// outside an agentctl Codex window. Codex picks its own session ID and
// reports it in the first SessionStart, which fires lazily at the first
// prompt. See docs/design/multi-harness.md.
type codexHarness struct{}

func (codexHarness) Name() string   { return Codex }
func (codexHarness) Binary() string { return "codex" }

func (codexHarness) Caps() Caps {
	return Caps{
		ResumeByID:      true,
		BlockingPreTool: true,
		BlockedSignal:   true,
		PermissionModes: true,
		TrustDialog:     true,
		PaneClassifier:  true,
	}
}

// codexEffort maps agentctl effort levels onto Codex's
// model_reasoning_effort. "auto" and anything unknown keep Codex's default.
var codexEffort = map[string]string{
	"low":    "low",
	"medium": "medium",
	"high":   "high",
	"xhigh":  "xhigh",
	"max":    "xhigh",
}

// codexPolicy is a Codex approval policy and sandbox for an agentctl
// permission mode.
type codexPolicy struct{ approval, sandbox string }

// codexPolicyFor maps agentctl's (Claude Code's) permission modes onto
// Codex's -a/-s. Interactive windows keep Codex's own prompts inside the
// workspace sandbox. Worker modes run unattended (-a never) with full disk
// and network access: workspace-write keeps every .git dir read-only, so a
// worker could not commit in its worktree (whose gitdir is in the main
// checkout's .git/worktrees), and agentctl's PreToolUse gate (blocked
// commands, dispatch/cron approval popups, tamper rules) is the guard, as it
// is for Claude's auto mode.
func codexPolicyFor(mode string) codexPolicy {
	switch mode {
	case "auto", "bypassPermissions", "dontAsk":
		return codexPolicy{"never", "danger-full-access"}
	case "plan":
		return codexPolicy{"on-request", "read-only"}
	}
	return codexPolicy{"on-request", "workspace-write"}
}

// IsClaudeModel reports whether model is a Claude name or model ID, which
// Codex drops from a launch (see claudeModel).
func IsClaudeModel(model string) bool { return claudeModel(model) }

// claudeModel reports whether model is a Claude alias or model ID, which a
// shared agent config may carry and Codex cannot run.
func claudeModel(model string) bool {
	switch strings.ToLower(model) {
	case "opus", "sonnet", "haiku", "opusplan", "default", "best":
		return true
	}
	return strings.HasPrefix(strings.ToLower(model), "claude-")
}

// codexNoTTY turns off TTY exec sessions. With them the model can start a
// shell as a long-running session (exec_command with tty: true, which the
// PreToolUse hook sees only as `bash`) and type commands into it with
// write_stdin, which fires no hook at all: every command typed that way
// would bypass agentctl's bash gate, the only guard for a worker. With TTY
// sessions off Codex refuses tty: true, and a non-TTY session's stdin is
// closed ("write_stdin failed: stdin is closed for this session"), so every
// command the model runs is an exec_command the hook sees. Verified live
// on codex 0.178; `--disable unified_exec` alone changes nothing.
const codexNoTTY = "--disable unified_exec_tty"

// CodexLaunchMarker is the flag pair every agentctl-launched codex carries in
// its argv, which the reaper uses to tell those processes from a codex the
// user started by hand: Codex has no per-instance path in its command line
// (pi's bridge extension path), so the instance boundary is the tmux server
// the process descends from (see internal/reaper).
const CodexLaunchMarker = "--no-daemon " + codexNoTTY

// Command returns the codex command line:
//
//	codex --no-daemon --disable unified_exec_tty [-m <model>] [-c model_reasoning_effort=<e>] -a <approval> -s <sandbox>
//	      [-c developer_instructions=<TOML string>] [-- <message>]
//
// or, to continue a session, `codex resume --no-daemon ... <id>` (`codex
// fork` with ForkSession). The system prompt (agent body plus agentctl's
// preamble) goes in as developer_instructions, encoded as a TOML basic
// string because -c parses its value as TOML: Codex has no flag that reads
// it from a file (`developer_instructions=@file` is taken literally). The
// launcher writes the whole command into a launch script, so the text never
// passes through tmux send-keys. Codex has no session-ID flag (SessionID is
// ignored) and no session name.
func (codexHarness) Command(inv Invocation) (string, error) {
	var b strings.Builder
	b.WriteString("codex")
	switch {
	case inv.Resume != "" && inv.ForkSession:
		b.WriteString(" fork")
	case inv.Resume != "":
		b.WriteString(" resume")
	case inv.ForkSession:
		return "", fmt.Errorf("codex: fork needs a session to fork from")
	}
	b.WriteString(" " + CodexLaunchMarker)
	if inv.Model != "" && !claudeModel(inv.Model) {
		b.WriteString(" -m " + shellquote.Quote(inv.Model))
	}
	if e, ok := codexEffort[inv.Effort]; ok {
		b.WriteString(" -c " + shellquote.Quote("model_reasoning_effort="+codexhome.TOMLString(e)))
	}
	p := codexPolicyFor(inv.PermissionMode)
	b.WriteString(" -a " + p.approval + " -s " + p.sandbox)
	if inv.SystemPrompt != "" && inv.Resume == "" {
		b.WriteString(" -c " + shellquote.Quote("developer_instructions="+codexhome.TOMLString(inv.SystemPrompt)))
	}
	if inv.Resume != "" {
		b.WriteString(" " + shellquote.Quote(inv.Resume))
	}
	if inv.Message != "" {
		// "--" so a prompt starting with "-" is not read as a flag.
		b.WriteString(" -- " + shellquote.Quote(inv.Message))
	}
	return b.String(), nil
}

// RestoreCommand resumes the saved session and falls back to a fresh one
// when that fails (a rollout that is gone). With no session ID known (a
// window whose first prompt never came, so Codex never started a session)
// or one that may not be resumed, it starts fresh.
func (h codexHarness) RestoreCommand(inv Invocation, sessionID string, resume bool) (string, error) {
	inv.SessionID, inv.Resume, inv.ForkSession = "", "", false
	fresh, err := h.Command(inv)
	if err != nil || !resume || sessionID == "" {
		return fresh, err
	}
	inv.Resume = sessionID
	resumed, err := h.Command(inv)
	if err != nil {
		return "", err
	}
	return resumed + " || " + fresh, nil
}

// LaunchEnv: Codex needs nothing beyond the generic agentctl window env
// (AGENTCTL_HARNESS=codex is what lets its global hooks act).
func (codexHarness) LaunchEnv(EnvParams) map[string]string { return map[string]string{} }

// Seams for tests.
var (
	codexLookPath = exec.LookPath
	codexPrefix   = codexHookPrefix
)

// SetCodexSeamsForTest replaces the codex binary lookup and the hook
// command prefix, and returns a restore func.
func SetCodexSeamsForTest(lookPath func(string) (string, error), prefix func() string) (restore func()) {
	oldL, oldP := codexLookPath, codexPrefix
	codexLookPath, codexPrefix = lookPath, prefix
	return func() { codexLookPath, codexPrefix = oldL, oldP }
}

// codexHookPrefix is the command prefix agentctl's Codex hooks run: bare
// "agentctl" when that is on PATH, else the quoted path of this binary.
func codexHookPrefix() string {
	if p, err := selfpath.Persisted(selfpath.Lookup, exec.LookPath, os.TempDir()); err == nil {
		return p
	}
	return selfpath.Quote(selfpath.Path())
}

// CodexHooks returns agentctl's Codex hooks with the current command prefix.
func CodexHooks() []codexhome.Hook { return codexhome.AgentctlHooks(codexPrefix()) }

// preflight fails a launch before it creates anything when codex is not
// installed, instead of opening a window whose program exits at once.
func (codexHarness) preflight() error {
	if _, err := codexLookPath("codex"); err != nil {
		return fmt.Errorf("codex harness: the codex binary is not on PATH (install Codex CLI): %w", err)
	}
	return nil
}

// PrepareWorkspace checks that codex is installed, makes sure agentctl's
// hooks are in $CODEX_HOME/hooks.json and trusted, and marks the launch
// directory a trusted folder so the TUI does not stop on its trust prompt.
func (h codexHarness) PrepareWorkspace(ws Workspace) (Prepared, error) {
	if err := h.preflight(); err != nil {
		return Prepared{}, err
	}
	dir := codexhome.Dir()
	if _, err := codexhome.Install(dir, CodexHooks()); err != nil {
		return Prepared{}, fmt.Errorf("codex harness: installing hooks (refusing to launch without agentctl's hooks): %w", err)
	}
	if ws.WorkDir != "" {
		trusted, err := codexhome.TrustProject(dir, ws.WorkDir)
		switch {
		case err != nil:
			logging.Warn("codex harness: trusting %s: %v (the TUI will ask)", ws.WorkDir, err)
		case !trusted:
			logging.Warn("codex harness: %s is marked untrusted in %s; left as is", ws.WorkDir, filepath.Join(dir, codexhome.ConfigFile))
		}
	}
	return Prepared{}, nil
}

// SessionLogPath is the rollout file the SessionStart payload names
// ($CODEX_HOME/sessions/YYYY/MM/DD/rollout-<time>-<session>.jsonl).
func (codexHarness) SessionLogPath(_, _, transcriptPath string) string {
	if transcriptPath != "" && filepath.IsAbs(transcriptPath) {
		return transcriptPath
	}
	return ""
}

// LaunchLogPath is unknown before launch: Codex creates the rollout at the
// first prompt and reports it at SessionStart.
func (codexHarness) LaunchLogPath(_, _, _ string) string { return "" }

// ParseTranscript reads a rollout; internal/transcript normalizes its records
// into Claude Code's shape (messages, exec tool calls as Bash, per-request
// usage), and skips record types it does not know.
func (codexHarness) ParseTranscript(r io.Reader) ([]logstream.Entry, error) {
	return logstream.ReadAll(r)
}

// ClassifyPane reads Codex's TUI: the input box, the in-flight status line,
// and the approval, folder-trust and hooks-review dialogs.
func (codexHarness) ClassifyPane(text string) panestate.Verdict {
	return panestate.ClassifyCodex(text)
}
