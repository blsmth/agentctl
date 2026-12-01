package demo

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// storyScene is an idle orchestrator with three turns and two worker
// scripts.
const storyScene = `
projects:
  - name: acme-api
  - name: billing-svc
workers:
  - agent: go-engineer
    project: acme-api
    title: Orders Rate Limiter
    pr: 64
    entries:
      - say: Opened PR 64.
  - key: billing
    agent: go-engineer
    prompt_contains: idempotency
    entries:
      - say: Opened PR 31.
  - key: review
    agent: code-reviewer
    end: blocked
    permission: {command: gh pr review 64 --approve}
    entries:
      - say: Looks good.
windows:
  - key: orch
    project: acme-api
    agent: orchestrator
    reply:
      - trigger: prompt
        entries:
          - say: Splitting it.
      - trigger: {after: [go-engineer]}
        entries:
          - say: Both are up.
      - trigger: {after: review}
        entries:
          - say: Merging.
steps:
  - attach: orch
  - screenshot
`

func TestParseStoryboard(t *testing.T) {
	s, err := ParseScene([]byte(storyScene))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Workers) != 3 {
		t.Fatalf("workers = %d", len(s.Workers))
	}
	w0 := s.Workers[0]
	if w0.Key != "go-engineer" || w0.End != "done" || w0.Model != "claude-opus-5-5" {
		t.Errorf("worker defaults = key %q end %q model %q", w0.Key, w0.End, w0.Model)
	}
	if p := s.Workers[2].Permission; p == nil || p.Title != "Bash command" {
		t.Errorf("blocked worker permission = %+v", p)
	}
	orch, _ := s.Window("orch")
	turns := orch.Reply.Turns
	if len(turns) != 3 || !turns[0].Trigger.IsPrompt() || turns[1].Trigger.IsPrompt() {
		t.Fatalf("turns = %+v", turns)
	}
	if got := s.afterKeys(turns[1].Trigger.After); !reflect.DeepEqual(got, []string{"go-engineer", "billing"}) {
		t.Errorf("after go-engineer = %q, want both go-engineer scripts", got)
	}
	resolved := s.resolveAfter(orch)
	if got := resolved.Reply.Turns[2].Trigger.After; !reflect.DeepEqual(got, []string{"review"}) {
		t.Errorf("resolved after = %q", got)
	}
	if !reflect.DeepEqual(orch.Reply.Turns[1].Trigger.After, []string{"go-engineer"}) {
		t.Error("resolveAfter changed the scene's window")
	}
	agents := s.Agents()
	for _, a := range []string{"code-reviewer", "go-engineer", "orchestrator"} {
		if !strings.Contains(strings.Join(agents, ","), a) {
			t.Errorf("Agents() = %q, missing %s", agents, a)
		}
	}
}

func TestParseStoryboardErrors(t *testing.T) {
	tests := []struct{ name, old, new, want string }{
		{"worker without agent", "  - key: billing\n    agent: go-engineer\n", "  - key: billing\n", "workers[1] (billing).agent: required"},
		{"worker unknown key", "    prompt_contains: idempotency\n", "    prompt_contains: idempotency\n    colour: red\n", "field colour not found"},
		{"worker bad end", "    end: blocked\n", "    end: crashed\n", `end: "crashed"`},
		{"blocked without permission", "    permission: {command: gh pr review 64 --approve}\n", "", "permission: required with end blocked"},
		{"permission without blocked", "    end: blocked\n", "", "permission: only valid with end blocked"},
		{"duplicate worker key", "  - key: billing\n", "  - key: go-engineer\n", `duplicate key "go-engineer"`},
		{"worker unknown project", "    project: acme-api\n    title", "    project: nope\n    title", `workers[0] (go-engineer).project: unknown project "nope"`},
		{"worker without entries", "      - say: Looks good.\n", "", "workers[2] (review).entries: at least one entry"},
		{"worker user entry", "      - say: Opened PR 31.\n", "      - user: hi\n", "workers[1] (billing).entries[0]: user is what the scene types"},
		{"after names nothing", "{after: review}", "{after: nobody}", `reply.turns[2].trigger.after: no worker script with key or agent "nobody"`},
		{"after empty", "{after: review}", "{after: []}", "trigger.after: name at least one worker"},
		{"bad trigger scalar", "      - trigger: prompt\n", "      - trigger: later\n", `trigger "later" is not prompt`},
		{"first turn after", "      - trigger: prompt\n", "      - trigger: {after: review}\n", "turns[0].trigger: the first turn is started by the typed prompt"},
		{"mixed reply forms", "      - trigger: prompt\n        entries:\n          - say: Splitting it.\n", "      - say: Splitting it.\n", "reply mixes entries and turns"},
		{"turn without entries", "      - trigger: {after: review}\n        entries:\n          - say: Merging.\n", "      - trigger: {after: review}\n", "turns[2].entries: at least one entry"},
		{"turn unknown key", "      - trigger: prompt\n", "      - trigger: prompt\n        when: now\n", "field when not found"},
		{"turn entry error", "          - say: Merging.\n", "          - say: Merging.\n            delay: 1h\n", `turns[2].entries[0].delay: "1h"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(storyScene, tt.old) {
				t.Fatalf("scene has no %q", tt.old)
			}
			_, err := ParseScene([]byte(strings.Replace(storyScene, tt.old, tt.new, 1)))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v\nwant it to contain %q", err, tt.want)
			}
		})
	}
}

func TestMatchWorker(t *testing.T) {
	s, err := ParseScene([]byte(storyScene))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		launch  workerLaunch
		wantKey string
	}{
		{"agent and project", workerLaunch{agent: "go-engineer", project: "acme-api", prompt: "Add a limiter"}, "go-engineer"},
		{"prompt any case", workerLaunch{agent: "go-engineer", project: "billing-svc", prompt: "Honour the Idempotency-Key header"}, "billing"},
		{"no prompt match", workerLaunch{agent: "go-engineer", project: "billing-svc", prompt: "Backfill totals"}, ""},
		{"other agent", workerLaunch{agent: "docs-writer", project: "acme-api", prompt: "x"}, ""},
		{"any project", workerLaunch{agent: "code-reviewer", project: "docs-site", prompt: "Review PR 64"}, "review"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, ok := matchWorker(s.Workers, tt.launch)
			if ok != (tt.wantKey != "") || w.Key != tt.wantKey {
				t.Errorf("matchWorker = %q %v, want %q", w.Key, ok, tt.wantKey)
			}
		})
	}
}

func TestWorkersRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "storyboard")
	if ws, err := readWorkers(dir); err != nil || ws != nil {
		t.Fatalf("missing file = %v %v", ws, err)
	}
	s, err := ParseScene([]byte(storyScene))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWorkers(dir, s.Workers); err != nil {
		t.Fatal(err)
	}
	got, err := readWorkers(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, s.Workers) {
		t.Errorf("round trip =\n%+v\nwant\n%+v", got, s.Workers)
	}
	if fi, err := os.Stat(filepath.Join(dir, endedDir)); err != nil || !fi.IsDir() {
		t.Errorf("ended dir not created: %v", err)
	}
	if _, ok := readEnded(dir, []string{"billing"}); ok {
		t.Error("readEnded reported a worker that never ended")
	}
	e := workerEnded{Key: "billing", Agent: "go-engineer", Project: "billing-svc", End: "done", Result: "Opened PR 31."}
	if err := writeEnded(dir, e); err != nil {
		t.Fatal(err)
	}
	if ended, ok := readEnded(dir, []string{"billing"}); !ok || ended[0] != e {
		t.Errorf("readEnded = %+v %v", ended, ok)
	}
}

func TestWorkerEndedNotice(t *testing.T) {
	tests := []struct {
		e    workerEnded
		want string
	}{
		{workerEnded{Agent: "go-engineer", Project: "billing-svc", Result: "Opened PR 31."}, "go-engineer (billing-svc): Opened PR 31."},
		{workerEnded{Agent: "go-engineer"}, "go-engineer: finished its turn"},
		{workerEnded{Agent: "code-reviewer", End: "blocked"}, "code-reviewer: is waiting on a permission prompt"},
	}
	for _, tt := range tests {
		if got := tt.e.notice(); got != tt.want {
			t.Errorf("notice() = %q, want %q", got, tt.want)
		}
	}
}

func TestProjectOf(t *testing.T) {
	home := t.TempDir()
	tests := []struct{ dir, want string }{
		{filepath.Join(home, "code", "billing-svc"), "billing-svc"},
		{filepath.Join(home, "code", "billing-svc", ".worktrees", "agent-go-engineer-adhoc-1"), "billing-svc"},
		{filepath.Join(home, "elsewhere"), ""},
		{"/etc", ""},
	}
	for _, tt := range tests {
		if got := projectOf(home, tt.dir); got != tt.want {
			t.Errorf("projectOf(%q) = %q, want %q", tt.dir, got, tt.want)
		}
	}
}

func TestFallbackTitle(t *testing.T) {
	tests := []struct{ prompt, want string }{
		{"## Task\n\nAdd a token-bucket rate limiter to POST /v1/orders, 20 req/s", "Add a Token-bucket Rate Limiter"},
		{"Review PR 138 (webhook delivery retries) for retry caps", "Review PR 138"},
		{"fix the flaky test in the", "Fix the Flaky Test"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := fallbackTitle(tt.prompt); got != tt.want {
			t.Errorf("fallbackTitle(%q) = %q, want %q", tt.prompt, got, tt.want)
		}
	}
}

func TestClaudeShim(t *testing.T) {
	got := claudeShim("/x/it's/agentctl-demo", "/r/storyboard")
	want := "#!/bin/sh\nDEMO_STORYBOARD_DIR='/r/storyboard' exec '/x/it'\\''s/agentctl-demo' claude-stub \"$@\"\n"
	if got != want {
		t.Errorf("claudeShim =\n%s\nwant\n%s", got, want)
	}
}

// storyPane is a test pane whose storyboard dir is a temp dir.
func storyPane(t *testing.T, w Window) (*pane, *fakeHooks, *fakeClock, *bytes.Buffer) {
	t.Helper()
	p, h, c, out := testPane(t, w)
	p.spec.Storyboard = t.TempDir()
	return p, h, c, out
}

func TestPaneMultiTurn(t *testing.T) {
	w := Window{Mode: "bare", State: "idle", Reply: Reply{Turns: []Turn{
		{Entries: []ReplyEntry{{Entry: Entry{Say: "Dispatching two."}}}},
		{Trigger: Trigger{After: []string{"limiter", "billing"}}, Entries: []ReplyEntry{{Entry: Entry{Say: "Both are up."}}}},
		{Entries: []ReplyEntry{{Entry: Entry{Say: "Merged."}}}},
	}}}
	p, h, c, out := storyPane(t, w)
	// The workers end while the second turn waits: one on the first poll,
	// the other on the third.
	polls := 0
	sleep := c.sleep
	p.sleep = func(d time.Duration) {
		if d == endedPoll {
			polls++
			switch polls {
			case 1:
				_ = writeEnded(p.spec.Storyboard, workerEnded{Key: "billing", Agent: "go-engineer", Project: "billing-svc", Result: "Opened PR 31."})
			case 3:
				_ = writeEnded(p.spec.Storyboard, workerEnded{Key: "limiter", Agent: "go-engineer", Project: "acme-api", Result: "Opened PR 64."})
			}
		}
		sleep(d)
	}
	typeString(p, "Ship both\r")

	if polls != 3 {
		t.Errorf("waited %d polls, want 3", polls)
	}
	want := []string{"hook-user-prompt", "hook-check-done", "hook-user-prompt", "hook-check-done"}
	if !reflect.DeepEqual(h.calls, want) {
		t.Fatalf("calls = %q, want %q", h.calls, want)
	}
	if got := h.payloads[2]["prompt"]; got != "go-engineer (acme-api): Opened PR 64.\ngo-engineer (billing-svc): Opened PR 31." {
		t.Errorf("second turn prompt = %q", got)
	}
	if got := h.payloads[3]["last_assistant_message"]; got != "Both are up." {
		t.Errorf("Stop last_assistant_message = %q", got)
	}
	screen := lastScreen(out)
	order := []string{"❯ Ship both", "⏺ Dispatching two.", "✉ go-engineer (acme-api): Opened PR 64.", "✉ go-engineer (billing-svc): Opened PR 31.", "⏺ Both are up.", "✻ Brewed for"}
	at := 0
	for _, s := range order {
		i := strings.Index(screen[at:], s)
		if i < 0 {
			t.Fatalf("missing %q after offset %d in:\n%s", s, at, screen)
		}
		at += i + len(s)
	}

	// The third turn waits for a typed prompt.
	typeString(p, "merge\r")
	if n := len(h.calls); n != 6 || h.calls[4] != "hook-user-prompt" || h.payloads[4]["prompt"] != "merge" {
		t.Errorf("third turn calls = %q", h.calls)
	}
	if !strings.Contains(lastScreen(out), "⏺ Merged.") {
		t.Errorf("third turn not drawn:\n%s", lastScreen(out))
	}
	typeString(p, "again\r")
	if len(h.calls) != 6 {
		t.Error("Enter after the last turn played something")
	}
}

func TestPaneAfterTurnIgnoresEnter(t *testing.T) {
	w := Window{Mode: "bare", State: "idle", Reply: Reply{Turns: []Turn{
		{Entries: []ReplyEntry{{Entry: Entry{Say: "One."}}}},
		{Trigger: Trigger{After: []string{"x"}}, Entries: []ReplyEntry{{Entry: Entry{Say: "Two."}}}},
	}}}
	p, h, _, _ := storyPane(t, w)
	// Play the first turn without the wait loop: start runs nothing.
	p.start = func(func()) {}
	typeString(p, "go\r")
	p.mu.Lock()
	p.turn.done = true
	p.mu.Unlock()
	typeString(p, "more\r")
	if p.next != 1 || len(h.calls) != 0 {
		t.Errorf("Enter started the after-triggered turn: next %d calls %q", p.next, h.calls)
	}
}

func TestPlayWorker(t *testing.T) {
	script := WorkerScript{
		Key: "limiter", Agent: "go-engineer", Title: "Orders Rate Limiter", Kind: "build", PR: 64, End: "done",
		Entries: []ReplyEntry{
			{Entry: Entry{Tool: "Bash", Input: map[string]any{"command": "go test ./..."}, Result: "FAIL", Error: true}},
			{Entry: Entry{Say: "Opened PR 64."}},
		},
	}
	p, h, _, out := storyPane(t, Window{Mode: "auto", State: "idle"})
	p.spec.Project = "acme-api"
	p.playWorker(script, "## Task\n\nAdd a limiter\n\n## Launch facts")

	want := []string{"hook-user-prompt", "record", "hook-pre-tool", "hook-validate-bash", "hook-post-tool-failure", "record", "hook-check-done"}
	if !reflect.DeepEqual(h.calls, want) {
		t.Fatalf("calls = %q, want %q", h.calls, want)
	}
	if h.payloads[0]["prompt"] != "Add a limiter" {
		t.Errorf("prompt = %v", h.payloads[0]["prompt"])
	}
	if st := h.records[0].ShortTitle; st.Title != "Orders Rate Limiter" || st.Kind != "build" || !st.Final {
		t.Errorf("title record = %+v", st)
	}
	if r := h.records[1]; r.PRNumber != 64 || r.PRURL != PRURL("acme-api", 64) {
		t.Errorf("PR record = %d %q", r.PRNumber, r.PRURL)
	}
	if !strings.Contains(lastScreen(out), "✻ Brewed for") {
		t.Errorf("worker turn did not finish:\n%s", lastScreen(out))
	}
	ended, ok := readEnded(p.spec.Storyboard, []string{"limiter"})
	if !ok || ended[0] != (workerEnded{Key: "limiter", Agent: "go-engineer", Project: "acme-api", End: "done", Result: "Opened PR 64.", PR: 64}) {
		t.Errorf("ended = %+v %v", ended, ok)
	}
}

func TestPlayWorkerEnds(t *testing.T) {
	t.Run("idle", func(t *testing.T) {
		p, h, _, _ := storyPane(t, Window{Mode: "auto", State: "idle"})
		p.playWorker(WorkerScript{Key: "w", Agent: "a", End: "idle", Entries: []ReplyEntry{{Entry: Entry{Say: "Need input."}}}}, "Do it")
		if want := []string{"hook-user-prompt", "hook-check-done", "record"}; !reflect.DeepEqual(h.calls, want) {
			t.Fatalf("calls = %q, want %q", h.calls, want)
		}
		if r := h.records[0]; r.Done || r.TurnDone || !r.Seen {
			t.Errorf("idle end left done=%v turnDone=%v seen=%v", r.Done, r.TurnDone, r.Seen)
		}
	})
	t.Run("blocked", func(t *testing.T) {
		perm := &Permission{Title: "Bash command", Command: "psql -f m.sql", Description: "Apply the migration"}
		p, h, _, out := storyPane(t, Window{Mode: "auto", State: "idle", Permission: perm})
		p.playWorker(WorkerScript{Key: "w", Agent: "a", End: "blocked", Permission: perm, Entries: []ReplyEntry{{Entry: Entry{Say: "Applying."}}}}, "Do it")
		if want := []string{"hook-user-prompt", "hook-pre-tool", "hook-notify"}; !reflect.DeepEqual(h.calls, want) {
			t.Fatalf("calls = %q, want %q", h.calls, want)
		}
		if h.payloads[1]["tool_name"] != "Bash" || h.payloads[2]["notification_type"] != "permission_prompt" {
			t.Errorf("payloads = %v", h.payloads)
		}
		screen := lastScreen(out)
		for _, s := range []string{"Bash command", "psql -f m.sql", "Do you want to proceed?"} {
			if !strings.Contains(screen, s) {
				t.Errorf("missing %q in:\n%s", s, screen)
			}
		}
		if strings.Contains(screen, "Brewed") || strings.Contains(screen, "Thinking") {
			t.Errorf("blocked pane shows a footer or spinner:\n%s", screen)
		}
		if ended, ok := readEnded(p.spec.Storyboard, []string{"w"}); !ok || ended[0].End != "blocked" {
			t.Errorf("ended = %+v %v", ended, ok)
		}
	})
}

func TestPersistAppendsFinalEntries(t *testing.T) {
	p, _, _, _ := storyPane(t, replyWindow())
	p.spec.SessionID = SessionID("orch")
	p.spec.Transcript = Transcript{Entries: []Entry{{User: "earlier"}, {Say: "earlier reply"}}}
	var log bytes.Buffer
	writes := 0
	p.appendLog = func(path string, data []byte) {
		if path != p.spec.LogPath {
			t.Errorf("append to %s", path)
		}
		writes++
		log.Write(data)
	}
	typeString(p, "Add rate limiting\r")

	var uuids []string
	var users, tools, results int
	sc := bufio.NewScanner(&log)
	for sc.Scan() {
		var rec map[string]any
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatalf("bad JSONL line %q: %v", sc.Text(), err)
		}
		if u, ok := rec["uuid"].(string); ok {
			uuids = append(uuids, u)
		}
		msg, _ := rec["message"].(map[string]any)
		switch c := msg["content"].(type) {
		case string:
			users++
		case []any:
			part, _ := c[0].(map[string]any)
			switch part["type"] {
			case "tool_use":
				tools++
			case "tool_result":
				results++
			}
		}
	}
	// The prompt, then two tool calls each with exactly one tool_use and
	// one result (a running call is written once it finishes).
	if users != 1 || tools != 2 || results != 2 {
		t.Errorf("users %d tools %d results %d in:\n%s", users, tools, results, log.String())
	}
	seen := map[string]bool{}
	for _, u := range uuids {
		if seen[u] {
			t.Errorf("duplicate uuid %s", u)
		}
		seen[u] = true
		if u == SessionID(p.spec.SessionID+"-0") {
			t.Errorf("appended line reuses the seeded transcript's first uuid")
		}
	}
	if writes < 3 {
		t.Errorf("%d appends, want one per finished entry", writes)
	}
}
