package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/tokens"
)

const codexTestID = "01a2847a-2187-78f1-96c5-e1d6773a281a"

// installCodexSession copies the scrubbed rollout (internal/transcript
// testdata) into a fake $CODEX_HOME/sessions tree, records the agent for it
// and returns the rollout path.
func installCodexSession(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../transcript/testdata/codex-rollout.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dir := filepath.Join(root, "2026", "12", "17")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-2026-12-17T09-48-46-"+codexTestID+".jsonl")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Not agentctl's (no recorded agent), a compressed rollout, a rollout
	// still being created (no newline yet) and a stray file are all skipped
	// or tolerated.
	other := "rollout-2026-12-17T10-00-00-01a2847a-9999-7000-8000-000000000001.jsonl"
	for name, body := range map[string]string{
		other: string(data),
		"rollout-2026-12-17T11-00-00-01a2847a-9999-7000-8000-000000000002.jsonl.zst": "zstd",
		"rollout-2026-12-17T12-00-00-01a2847a-9999-7000-8000-000000000003.jsonl":     `{"timestamp":"2026-12-17T17:00:00.000Z","type":"session_meta","payload":{"cwd":"/w"`,
		"notes.txt": "x",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	SetSessionDataDirForTest(t.TempDir())
	SetClaudeDirForTest(t.TempDir())
	SetCodexSessionsDirForTest(root)
	t.Cleanup(func() {
		SetSessionDataDirForTest("")
		SetClaudeDirForTest("")
		SetCodexSessionsDirForTest("")
	})
	if err := RecordAgent(codexTestID, "codex-tester"); err != nil {
		t.Fatal(err)
	}
	// A partial rollout with a recorded agent is listed, not an error.
	if err := RecordAgent("01a2847a-9999-7000-8000-000000000003", "codex-tester"); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFindRecentSessionsIncludesCodex(t *testing.T) {
	installCodexSession(t)
	got, err := FindRecentSessions(0, 100*365*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var s Session
	for _, c := range got {
		if c.ID == codexTestID {
			s = c
		}
		if strings.HasSuffix(c.LogFile, ".zst") || strings.Contains(c.ID, "9999-7000-8000-000000000001") || strings.Contains(c.ID, "000000000002") {
			t.Errorf("listed a session that is not agentctl's or not readable: %+v", c)
		}
	}
	if s.ID == "" {
		t.Fatalf("codex session missing from %+v", got)
	}
	if s.Agent != "codex-tester" || s.Harness != "codex" || NormalizeProjectName(s.Project) != "repo" {
		t.Errorf("session = %+v (project %q)", s, NormalizeProjectName(s.Project))
	}
	if s.StartTime.IsZero() || !s.EndTime.After(s.StartTime) {
		t.Errorf("time range = %v .. %v", s.StartTime, s.EndTime)
	}
}

func TestCodexParseSummaryAndCost(t *testing.T) {
	path := installCodexSession(t)
	s := Session{ID: codexTestID, Agent: "codex-tester", LogFile: path, Harness: "codex"}
	sum, err := ParseSummary(s)
	if err != nil {
		t.Fatal(err)
	}
	// 8 model requests; the text and tool-call records are not turns.
	if sum.TurnCount != 8 || len(sum.TurnMetrics) != 8 {
		t.Errorf("turns = %d, metrics = %d, want 8", sum.TurnCount, len(sum.TurnMetrics))
	}
	// Cumulative input 100873 of which 97827 cached: never summed twice.
	if sum.TotalInputTokens != 3046 || sum.CacheReadTokens != 97827 || sum.TotalOutputTokens != 316 || sum.CacheCreateTokens != 0 {
		t.Errorf("tokens: input %d cache read %d output %d cache write %d", sum.TotalInputTokens, sum.CacheReadTokens, sum.TotalOutputTokens, sum.CacheCreateTokens)
	}
	if sum.ModelName != "gpt-6.3-astra" || sum.Cwd != "/private/tmp/codex-capture/repo" {
		t.Errorf("model %q cwd %q", sum.ModelName, sum.Cwd)
	}
	if len(sum.UserMsgs) != 3 || sum.UserMsgs[2] != "Run the shell command 'sleep 30' and then say done." {
		t.Errorf("user messages = %q", sum.UserMsgs)
	}
	var cmds []string
	for _, c := range sum.ToolCalls {
		if c.Name != "Bash" {
			t.Errorf("tool call %+v, want Bash", c)
		}
		cmds = append(cmds, c.Detail)
	}
	if got, want := strings.Join(cmds, "|"), "echo hi > tui.txt|cat tui.txt|echo DENYJSON|echo EXIT2ME|echo ASKME|sleep 30"; got != want {
		t.Errorf("commands = %q, want %q", got, want)
	}

	// A ChatGPT-login rollout (rate_limits.plan_type "team") is plan usage.
	billing := BillingFor(s, sum.ModelName, nil)
	if billing != BillingSub {
		t.Errorf("billing = %v, want sub", billing)
	}
	// Priced per request: 3046 uncached + 97827 cached + 316 output at gpt-6.3-astra's rates.
	p := tokens.Lookup("gpt-6.3-astra")
	if !p.HasPricing() {
		t.Fatal("gpt-6.3-astra has no price")
	}
	c := CostOfSummary(sum, billing)
	want := (3046*p.Pricing.InputPerMTok + 97827*p.Pricing.CacheReadPerMTok + 316*p.Pricing.OutputPerMTok) / 1e6
	if !c.Known || c.USD < want*0.999 || c.USD > want*1.001 || c.USD <= 0 {
		t.Errorf("cost = %+v, want ≈ %.4f", c, want)
	}
}

// TestCodexUnknownModelCostIsUnknown: a model no table prices is cost
// unknown, not $0.
func TestCodexUnknownModelCostIsUnknown(t *testing.T) {
	path := installCodexSession(t)
	data, _ := os.ReadFile(path)
	renamed := filepath.Join(filepath.Dir(path), "rollout-2026-12-17T13-00-00-01a2847a-8888-7000-8000-000000000001.jsonl")
	if err := os.WriteFile(renamed, []byte(strings.ReplaceAll(string(data), "gpt-6.3-astra", "gpt-9-nova")), 0o600); err != nil {
		t.Fatal(err)
	}
	sum, err := ParseSummary(Session{ID: "x", LogFile: renamed, Harness: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	c := CostOfSummary(sum, BillingMetered)
	if c.Known || c.USD != 0 {
		t.Errorf("unknown model cost = %+v, want unknown", c)
	}
	// API-key billing for an unpriced model is unknown too, and a priced
	// one is metered, when the rollout has no plan.
	noPlan := strings.ReplaceAll(string(data), `"plan_type":"team"`, `"plan_type":null`)
	apiPath := filepath.Join(filepath.Dir(path), "rollout-2026-12-17T13-30-00-01a2847a-8888-7000-8000-000000000002.jsonl")
	if err := os.WriteFile(apiPath, []byte(noPlan), 0o600); err != nil {
		t.Fatal(err)
	}
	if b := BillingFor(Session{LogFile: apiPath, Harness: "codex"}, "gpt-6.3-astra", nil); b != BillingMetered {
		t.Errorf("api-key priced billing = %v, want metered", b)
	}
	if b := BillingFor(Session{LogFile: apiPath, Harness: "codex"}, "gpt-9-nova", nil); b != BillingUnknown {
		t.Errorf("api-key unpriced billing = %v, want unknown", b)
	}
}

func TestHarnessOfCodex(t *testing.T) {
	installCodexSession(t)
	if got := HarnessOf(codexTestID); got != "codex" {
		t.Errorf("HarnessOf(codex session) = %q", got)
	}
	if findCodexLog("../x") != "" || findCodexLog("") != "" {
		t.Error("findCodexLog accepted a bad id")
	}
}

func TestCodexSessionsRootIsLazyAndHermetic(t *testing.T) {
	t.Setenv("CODEX_HOME", "/elsewhere/codex")
	SetCodexSessionsDirForTest("")
	SetClaudeDirForTest("")
	if got := codexSessionsRoot(); got != "/elsewhere/codex/sessions" {
		t.Errorf("root = %q, want $CODEX_HOME/sessions", got)
	}
	SetClaudeDirForTest(t.TempDir())
	t.Cleanup(func() { SetClaudeDirForTest("") })
	if got := codexSessionsRoot(); got != "" {
		t.Errorf("root with Claude dir pinned = %q, want none", got)
	}
}

func TestRecordAgentRejectsPathIDs(t *testing.T) {
	SetSessionDataDirForTest(t.TempDir())
	t.Cleanup(func() { SetSessionDataDirForTest("") })
	if err := RecordAgent("../evil", "a"); err != nil || RecordedAgent("../evil") != "" {
		t.Error("recorded an agent under a path-like session id")
	}
}

func TestCodexSearch(t *testing.T) {
	path := installCodexSession(t)
	recs, err := extractRecords(path)
	if err != nil {
		t.Fatal(err)
	}
	var user, tool bool
	for _, r := range recs {
		user = user || r.role == "user" && strings.Contains(r.text, "sleep 30")
		tool = tool || r.source == "tool_use" && strings.Contains(r.text, "echo DENYJSON")
	}
	if !user || !tool {
		t.Errorf("search records missed the prompt (%v) or the command (%v): %d records", user, tool, len(recs))
	}
}
