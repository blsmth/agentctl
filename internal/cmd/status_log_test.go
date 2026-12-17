package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/closedlog"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/sessions"
	"github.com/blsmth/agentctl/internal/state"
)

var logNow = time.Date(2026, 12, 17, 10, 0, 20, 0, time.UTC)

func liveLogTarget(logPath string) statusTarget {
	r := fleet.Row{AgentState: state.AgentState{WindowID: "@9", SessionID: "a3f9c1d2-1", Name: "go-engineer", State: "working"}}
	sr := statusRow{row: r, handle: "a3f9c1", label: "fix flaky test"}
	sr.meta.LogPath = logPath
	return statusTarget{row: sr}
}

func TestStatusLogGolden(t *testing.T) {
	tgt := liveLogTarget("testdata/status_log_claude.jsonl")
	cases := []struct {
		name   string
		opts   StatusLogOptions
		golden string
	}{
		{"default", StatusLogOptions{}, "status_log_default.golden"},
		{"full", StatusLogOptions{Full: true}, "status_log_full.golden"},
		{"errors", StatusLogOptions{Errors: true}, "status_log_errors.golden"},
		{"json", StatusLogOptions{JSON: true}, "status_log_json.golden"},
		{"last", StatusLogOptions{Last: 2}, "status_log_last.golden"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := runStatusLog(&buf, tgt, tc.opts, time.UTC, logNow); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(buf.String(), "\x1b") {
				t.Error("output has an escape code")
			}
			checkGolden(t, tc.golden, buf.Bytes())
		})
	}
}

func TestStatusLogDefaultHidesToolOutput(t *testing.T) {
	var buf bytes.Buffer
	if err := runStatusLog(&buf, liveLogTarget("testdata/status_log_claude.jsonl"), StatusLogOptions{}, time.UTC, logNow); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Contains(out, "package foo") || strings.Contains(out, "exit status 1") {
		t.Errorf("tool results shown without --full:\n%s", out)
	}
	if !strings.Contains(out, "(running)") {
		t.Errorf("trailing call not marked running:\n%s", out)
	}
	buf.Reset()
	_ = runStatusLog(&buf, liveLogTarget("testdata/status_log_claude.jsonl"), StatusLogOptions{JSON: true}, time.UTC, logNow)
	if strings.Contains(buf.String(), "hunter2\nexit") || strings.Contains(buf.String(), `"text":`) {
		t.Errorf("--json without --full carries results:\n%s", buf.String())
	}
}

func TestStatusLogJSONShape(t *testing.T) {
	var buf bytes.Buffer
	if err := runStatusLog(&buf, liveLogTarget("testdata/status_log_claude.jsonl"), StatusLogOptions{JSON: true, Full: true}, time.UTC, logNow); err != nil {
		t.Fatal(err)
	}
	var evs []map[string]any
	if err := json.Unmarshal(buf.Bytes(), &evs); err != nil {
		t.Fatal(err)
	}
	if len(evs) == 0 || evs[0]["kind"] == nil || evs[0]["ts"] == nil || evs[0]["is_error"] == nil {
		t.Errorf("shape: %v", evs)
	}
}

func TestStatusLogPi(t *testing.T) {
	var buf bytes.Buffer
	if err := runStatusLog(&buf, liveLogTarget("testdata/status_log_pi.jsonl"), StatusLogOptions{Last: 100}, time.UTC, logNow); err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "status_log_pi.golden", buf.Bytes())
}

func TestStatusLogSinceInvalid(t *testing.T) {
	err := runStatusLog(&bytes.Buffer{}, liveLogTarget("testdata/status_log_claude.jsonl"), StatusLogOptions{Since: "soon"}, time.UTC, logNow)
	if err == nil {
		t.Error("want an error for a bad --since")
	}
}

func TestStatusLogNoTranscript(t *testing.T) {
	var buf bytes.Buffer
	err := runStatusLog(&buf, liveLogTarget(""), StatusLogOptions{}, time.UTC, logNow)
	if err == nil || !strings.Contains(err.Error(), "no transcript") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(buf.String(), "a3f9c1") || !strings.Contains(buf.String(), "go-engineer") {
		t.Errorf("known facts not printed:\n%s", buf.String())
	}
	// A recorded path that does not exist is the same as none.
	if err := runStatusLog(&bytes.Buffer{}, liveLogTarget("testdata/missing.jsonl"), StatusLogOptions{}, time.UTC, logNow); err == nil {
		t.Error("missing file: want an error")
	}
}

func TestStatusLogClosedHandle(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "projects", "-x-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	// Another, newer log in the same project dir must never be picked.
	data, _ := os.ReadFile("testdata/status_log_claude.jsonl")
	if err := os.WriteFile(filepath.Join(proj, "1234beef-3.jsonl"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	other := []byte(`{"type":"user","timestamp":"2026-12-18T10:00:00.000Z","message":{"role":"user","content":"WRONG SESSION"}}` + "\n")
	if err := os.WriteFile(filepath.Join(proj, "ffff0000-9.jsonl"), other, 0o644); err != nil {
		t.Fatal(err)
	}
	sessions.SetClaudeDirForTest(root)
	t.Cleanup(func() { sessions.SetClaudeDirForTest("") })

	rec := closedlog.Record{SessionID: "1234beef-3", WindowID: "@50", Agent: "go-engineer", ShortTitle: "old", ProjectDir: "/x/proj"}
	rows, ix := resolveFixture()
	tgt, err := resolveTarget(rows, ix, "1234be")
	if err != nil || tgt.closed == nil {
		t.Fatalf("resolve: %+v, %v", tgt, err)
	}
	tgt.closed.Closed = &rec

	var buf bytes.Buffer
	if err := runStatusLog(&buf, tgt, StatusLogOptions{}, time.UTC, logNow); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Contains(out, "WRONG SESSION") || !strings.Contains(out, "Fix the flaky test") || !strings.Contains(out, "state=closed") {
		t.Errorf("closed output:\n%s", out)
	}
	if strings.Contains(out, "(running)") {
		t.Errorf("a closed session's last call is not running:\n%s", out)
	}
}

func TestStatusLogRemoteRefRefused(t *testing.T) {
	old := hostNamesFn
	hostNamesFn = func() []string { return []string{"homelab"} }
	t.Cleanup(func() { hostNamesFn = old })
	err := RunStatusLog("homelab:@12", StatusLogOptions{})
	if err == nil || !strings.Contains(err.Error(), "remote transcripts aren't available yet") {
		t.Errorf("err = %v", err)
	}
}

func TestStatusLogDaySeparatorsAndEntities(t *testing.T) {
	var buf bytes.Buffer
	if err := runStatusLog(&buf, liveLogTarget("testdata/status_log_days.jsonl"), StatusLogOptions{Last: 100}, time.UTC, logNow); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Contains(out, "&gt;") || strings.Contains(out, "&amp;") || !strings.Contains(out, `2>&1 | tail -8" completed`) {
		t.Errorf("entities not decoded:\n%s", out)
	}
	if n := strings.Count(out, "--- "); n != 2 {
		t.Errorf("separators = %d, want 2 (first event not today, then the day change):\n%s", n, out)
	}
	checkGolden(t, "status_log_days.golden", buf.Bytes())
}

func TestStatusLogNoSeparatorWhenAllToday(t *testing.T) {
	var buf bytes.Buffer
	if err := runStatusLog(&buf, liveLogTarget("testdata/status_log_claude.jsonl"), StatusLogOptions{}, time.UTC, logNow); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "--- ") {
		t.Errorf("separator for today's events:\n%s", buf.String())
	}
}
