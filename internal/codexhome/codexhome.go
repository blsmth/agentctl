// Package codexhome manages the parts of Codex CLI's home dir ($CODEX_HOME,
// default ~/.codex) that agentctl needs for a Codex window: its hook
// commands in hooks.json, the hook trust entries Codex wants in config.toml
// before it runs them, and folder trust for the directories agentctl
// launches Codex in.
//
// Both files are shared with the user's own Codex use and with concurrent
// launches, so every change is made under a lock file, written atomically,
// and limited to agentctl's own entries: hooks.json keeps every other hook
// and key, and config.toml is only appended to (or has one agentctl-owned
// line replaced), so comments and formatting survive.
package codexhome

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
)

// EnvHome is the variable Codex reads its home dir from.
const EnvHome = "CODEX_HOME"

// HooksFile and ConfigFile are the files under the home dir agentctl edits.
const (
	HooksFile  = "hooks.json"
	ConfigFile = "config.toml"
	lockFile   = ".agentctl.lock"
)

// HarnessArg marks a hook command as agentctl's Codex hook: every command
// agentctl writes ends with it, and it is how agentctl's own entries are told
// apart from the user's.
const HarnessArg = "--harness codex"

// Dir returns Codex's home dir: $CODEX_HOME, else ~/.codex. "" when neither
// is known.
func Dir() string {
	if d := os.Getenv(EnvHome); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// Hook is one agentctl hook handler, in its own matcher group.
type Hook struct {
	// Event is Codex's event name ("PreToolUse").
	Event string
	// Matcher is the group's tool-name regex; "" = every tool.
	Matcher string
	Command string
	// Timeout is in seconds. Codex defaults it to 600 (1 for SessionEnd and
	// Interrupt) and caps SessionEnd and Interrupt at 3.
	Timeout int
}

// sessionEndMaxTimeout is Codex's cap for SessionEnd and Interrupt hooks.
const sessionEndMaxTimeout = 3

// normalizedTimeout is the timeout Codex uses for h (normalize_command_hook
// in codex-rs hooks/src/engine/discovery.rs).
func (h Hook) normalizedTimeout() int {
	switch h.Event {
	case "SessionEnd", "Interrupt":
		t := h.Timeout
		if t == 0 {
			t = 1
		}
		return min(max(t, 1), sessionEndMaxTimeout)
	}
	if h.Timeout == 0 {
		return 600
	}
	return max(h.Timeout, 1)
}

// SnakeEvent is the event label Codex uses in trust keys ("pre_tool_use").
func SnakeEvent(event string) string {
	var b strings.Builder
	for i, r := range event {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Hash is the trusted_hash Codex expects for h: "sha256:" and the hex
// SHA-256 of the compact, key-sorted JSON of the hook's normalized identity
// (hook_hash and version_for_toml in codex-rs). The handler is serialized
// with only the fields agentctl sets; a status message, async flag or
// on-failure policy would change it.
func Hash(h Hook) string {
	var b strings.Builder
	b.WriteString(`{"event_name":`)
	writeJSONString(&b, SnakeEvent(h.Event))
	b.WriteString(`,"hooks":[{"async":false,"command":`)
	writeJSONString(&b, h.Command)
	fmt.Fprintf(&b, `,"timeout":%d,"type":"command"}]`, h.normalizedTimeout())
	if h.Matcher != "" {
		b.WriteString(`,"matcher":`)
		writeJSONString(&b, h.Matcher)
	}
	b.WriteByte('}')
	sum := sha256.Sum256([]byte(b.String()))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// writeJSONString writes s as serde_json does: only '"', '\\' and control
// characters are escaped (Go's encoder also escapes <, > and &, which would
// change the hash).
func writeJSONString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}

// TrustKey is the config.toml key Codex stores h's trust under, for the hook
// at handler 0 of group index group in the hooks file at hooksPath (which
// must already be a real path).
func TrustKey(hooksPath string, h Hook, group int) string {
	return fmt.Sprintf("%s:%s:%d:0", hooksPath, SnakeEvent(h.Event), group)
}

// ValidateBashTimeout is the hook-validate-bash timeout in seconds, the same
// as Claude Code's (hooks.validateBashTimeoutSeconds): the approval popups
// must finish, and deny, before it fires.
const ValidateBashTimeout = 600

// TitleTimeout is the hook-title timeout in seconds, the same as Claude
// Code's (hooks.titleHookTimeoutSeconds). The Codex-side hook only detaches
// a copy of itself, so it returns long before.
const TitleTimeout = 30

// AgentctlHooks returns agentctl's Codex hooks, with every command run as
// `<prefix> <hook> --harness codex`. Each is its own matcher group.
//
// PermissionRequest (Codex is about to show its approval prompt) goes to
// hook-notify, which the Codex decoder turns into Claude Code's
// permission_prompt notification: the window shows blocked. Interrupt (Esc
// during a turn, which fires no Stop) goes to hook-interrupt.
//
// hook-title (the row title: first prompt, then the first Stop's refinement)
// comes after each event's own hook, so the groups already installed keep
// their indices and trust keys. Codex has no async hooks; hook-title hands
// its request to a detached process and returns at once. SessionStart gets
// none: Codex's is lazy and fires with the first prompt, whose
// UserPromptSubmit already titles the window.
func AgentctlHooks(prefix string) []Hook {
	cmd := func(hook string) string { return prefix + " " + hook + " " + HarnessArg }
	return []Hook{
		{Event: "SessionStart", Command: cmd("hook-session-start"), Timeout: 30},
		{Event: "UserPromptSubmit", Command: cmd("hook-user-prompt"), Timeout: 30},
		{Event: "UserPromptSubmit", Command: cmd("hook-title"), Timeout: TitleTimeout},
		{Event: "PreToolUse", Command: cmd("hook-pre-tool"), Timeout: 30},
		{Event: "PreToolUse", Matcher: "^Bash$", Command: cmd("hook-validate-bash"), Timeout: ValidateBashTimeout},
		{Event: "PermissionRequest", Command: cmd("hook-notify"), Timeout: 30},
		{Event: "PostToolUse", Command: cmd("hook-post-tool"), Timeout: 30},
		{Event: "Stop", Command: cmd("hook-check-done"), Timeout: 600},
		{Event: "Stop", Command: cmd("hook-title"), Timeout: TitleTimeout},
		{Event: "Interrupt", Command: cmd("hook-interrupt"), Timeout: sessionEndMaxTimeout},
		{Event: "SessionEnd", Command: cmd("hook-session-end"), Timeout: sessionEndMaxTimeout},
	}
}

// IsAgentctlCommand reports whether a hook command is one agentctl wrote.
func IsAgentctlCommand(cmd string) bool {
	return strings.Contains(cmd, " hook-") && strings.HasSuffix(strings.TrimSpace(cmd), " "+HarnessArg)
}

// realDir returns dir with symlinks resolved, creating it (0700) first when
// it does not exist.
func realDir(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("codex home dir unknown (set CODEX_HOME)")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating %s: %w", dir, err)
	}
	r, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", dir, err)
	}
	return r, nil
}

// withLock runs fn holding an exclusive flock on dir's agentctl lock file,
// so concurrent launches do not interleave their read-modify-writes.
func withLock(dir string, fn func() error) error {
	path := filepath.Join(dir, lockFile)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("opening lock %s: %w", path, err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("locking %s: %w", path, err)
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:errcheck
	return fn()
}

// readFile returns path's content; a missing file is empty.
func readFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// writeAtomic replaces path's content through a temp file and a rename in
// the same directory. A symlinked path (a dotfiles checkout) is written at
// its target, so the link survives. The mode of an existing file is kept.
func writeAtomic(path string, data []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	mode := os.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".agentctl-*")
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	if werr == nil {
		werr = f.Chmod(mode)
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, path)
	}
	if werr != nil {
		os.Remove(tmp)
		return fmt.Errorf("writing %s: %w", path, werr)
	}
	return nil
}
