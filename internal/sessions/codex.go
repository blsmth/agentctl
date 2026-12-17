package sessions

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/blsmth/agentctl/internal/codexhome"
	"github.com/blsmth/agentctl/internal/harness"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/transcript"
)

// codexDirOverride replaces Codex's session root for tests ("" =
// $CODEX_HOME/sessions, unless claudeDir is overridden, in which case Codex
// sessions are not read).
var codexDirOverride string

// SetCodexSessionsDirForTest points Codex session discovery at dir.
func SetCodexSessionsDirForTest(dir string) { codexDirOverride = dir }

// codexSessionsRoot returns the Codex session root to read, or "". CODEX_HOME
// is resolved on every call, never at init.
func codexSessionsRoot() string {
	if codexDirOverride != "" {
		return codexDirOverride
	}
	if claudeDir != "" {
		return "" // a test pinned Claude's dir; keep it hermetic
	}
	dir := codexhome.Dir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "sessions")
}

// agentHintDir holds one tiny file per Codex session naming the agentctl
// agent it ran as. Codex rollouts carry no agent tag (pi's bridge appends
// one, Claude writes agentSetting), so the SessionStart hook records it, and
// sessions Codex ran outside agentctl stay out of the per-agent reports.
func agentHintDir() string { return filepath.Join(sessionDataDir(), "_agent") }

// RecordAgent remembers that sessionID ran as the named agent. An empty agent
// is not recorded.
func RecordAgent(sessionID, agent string) error {
	if sessionID == "" || agent == "" || strings.ContainsAny(sessionID, `/\`) {
		return nil
	}
	dir := agentHintDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, sessionID), []byte(agent), 0o644)
}

// RecordedAgent returns the agent recorded for sessionID, or "".
func RecordedAgent(sessionID string) string {
	if sessionID == "" || strings.ContainsAny(sessionID, `/\`) {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(agentHintDir(), sessionID))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// codexRolloutID returns the session ID of a rollout file name, or "" for
// anything else: a compressed rollout (.jsonl.zst, which a later Codex may
// write and agentctl cannot read), a temp file or another record.
func codexRolloutID(name string) string {
	if !strings.HasSuffix(name, ".jsonl") {
		return ""
	}
	return transcript.CodexSessionID(name)
}

// findCodexSessionsIn adds the agentctl-launched Codex sessions under root
// (<root>/YYYY/MM/DD/rollout-<time>-<id>.jsonl) to result. Rollouts with no
// recorded agent are skipped, like pi sessions the bridge did not tag.
func findCodexSessionsIn(root string, result map[string][]Session) {
	if _, err := os.Stat(root); err != nil {
		if !os.IsNotExist(err) {
			logging.Debug("sessions: reading codex sessions dir %s: %v", root, err)
		}
		return
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil // unreadable entries are skipped, the walk goes on
		}
		id := codexRolloutID(d.Name())
		if id == "" {
			return nil
		}
		agent := RecordedAgent(id)
		if agent == "" {
			return nil
		}
		start, end := sessionTimeRange(path)
		if start.IsZero() {
			if info, err := d.Info(); err == nil {
				start = info.ModTime()
			}
		}
		result[agent] = append(result[agent], Session{
			ID:        id,
			Agent:     agent,
			Project:   codexProjectPath(codexCwd(path)),
			StartTime: start,
			EndTime:   end,
			LogFile:   path,
			Harness:   harness.Codex,
		})
		return nil
	})
}

// codexProjectPath turns a working directory into the display form
// decodeDirName gives a Claude project dir ("/Users-alice-src").
func codexProjectPath(cwd string) string {
	return "/" + strings.ReplaceAll(strings.Trim(cwd, "/"), "/", "-")
}

// codexMetaMaxLine bounds the session_meta line read for the cwd.
const codexMetaMaxLine = 1 << 20

// codexCwd reads the working directory from the rollout's first record, ""
// when the file has no session_meta yet or cannot be read.
func codexCwd(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	line, _ := readBoundedLine(bufio.NewReader(f), codexMetaMaxLine)
	var rec struct {
		Type    string `json:"type"`
		Payload struct {
			Cwd string `json:"cwd"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &rec) != nil || rec.Type != "session_meta" {
		return ""
	}
	return rec.Payload.Cwd
}

// findCodexLog returns the rollout for sessionID, or "".
func findCodexLog(sessionID string) string {
	root := codexSessionsRoot()
	if root == "" || sessionID == "" || strings.ContainsAny(sessionID, `/\*?[`) {
		return ""
	}
	matches, err := filepath.Glob(filepath.Join(root, "*", "*", "*", "rollout-*-"+sessionID+".jsonl"))
	if err != nil || len(matches) != 1 {
		return ""
	}
	return matches[0]
}

// CodexSubscription reports whether a Codex rollout was recorded under a
// ChatGPT login (plan usage, no per-token money): its token_count events
// carry rate_limits.plan_type, which an API-key session does not have. The
// file is streamed and the scan stops after the first few token_counts.
func CodexSubscription(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64*1024)
	plan, marker := []byte(`"plan_type":"`), []byte(`"token_count"`)
	for seen := 0; seen < codexPlanProbes; {
		line, err := r.ReadSlice('\n')
		if err == bufio.ErrBufferFull { // a long line (never a token_count): skip the rest
			for err == bufio.ErrBufferFull {
				_, err = r.ReadSlice('\n')
			}
		} else if bytes.Contains(line, marker) {
			if bytes.Contains(line, plan) {
				return true
			}
			seen++
		}
		if err != nil {
			if err != io.EOF {
				logging.Debug("sessions: scanning %s for plan type: %v", path, err)
			}
			return false
		}
	}
	return false
}

// codexPlanProbes is how many token_count events CodexSubscription looks at
// before deciding a session has no plan.
const codexPlanProbes = 5
