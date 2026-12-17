package statusline

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/windowstate"
)

func ctxPayload(pct float64) *Payload {
	return &Payload{ContextWindow: &ContextWindow{UsedPercentagePushed: &pct}}
}

func TestPersistWindowStateSkipsNoOpWrites(t *testing.T) {
	dir := t.TempDir()
	windowstate.SetDirForTest(dir)
	t.Cleanup(func() { windowstate.SetDirForTest("") })
	const w = "@9"
	rec := filepath.Join(dir, w+".json")

	// wrote reports whether f replaced the record file (writes are
	// temp file + rename, so the inode changes).
	wrote := func(f func()) bool {
		t.Helper()
		before, err := os.Stat(rec)
		if err != nil {
			t.Fatal(err)
		}
		f()
		after, err := os.Stat(rec)
		if err != nil {
			t.Fatal(err)
		}
		return !os.SameFile(before, after)
	}
	pushedAt := func() time.Time {
		var at time.Time
		_ = windowstate.UpdateMaybe(w, func(ws *windowstate.WindowState) bool { at = ws.CtxPushedAt; return false })
		return at
	}
	age := func(d time.Duration) {
		t.Helper()
		if err := windowstate.Update(w, func(ws *windowstate.WindowState) { ws.CtxPushedAt = ws.CtxPushedAt.Add(-d) }); err != nil {
			t.Fatal(err)
		}
	}

	// First push (no CtxPushedAt, source not statusline) writes.
	if err := windowstate.Update(w, func(ws *windowstate.WindowState) { ws.Model = "m" }); err != nil {
		t.Fatal(err)
	}
	if !wrote(func() { persistWindowState(ctxPayload(10), w, false) }) {
		t.Error("first push did not write")
	}
	first := pushedAt()
	if first.IsZero() {
		t.Fatal("CtxPushedAt not set by first push")
	}

	// Unchanged payload within the refresh window: no write.
	if wrote(func() { persistWindowState(ctxPayload(10), w, false) }) {
		t.Error("unchanged push within 60s wrote")
	}
	if !pushedAt().Equal(first) {
		t.Error("skipped push changed CtxPushedAt")
	}

	// A changed ctx% writes immediately, even with a fresh CtxPushedAt.
	if !wrote(func() { persistWindowState(ctxPayload(11), w, false) }) {
		t.Error("CtxPct change did not write")
	}

	// Unchanged payload after the refresh window: write, refreshing CtxPushedAt.
	age(ctxPushRefresh + time.Second)
	stale := pushedAt()
	if !wrote(func() { persistWindowState(ctxPayload(11), w, false) }) {
		t.Error("unchanged push after 60s did not write")
	}
	if !pushedAt().After(stale) {
		t.Error("CtxPushedAt not refreshed")
	}

	// Another writer's change is preserved by a skipped push.
	if err := windowstate.Update(w, func(ws *windowstate.WindowState) { ws.Branch = "feat" }); err != nil {
		t.Fatal(err)
	}
	persistWindowState(ctxPayload(11), w, false)
	var branch string
	_ = windowstate.UpdateMaybe(w, func(ws *windowstate.WindowState) bool { branch = ws.Branch; return false })
	if branch != "feat" {
		t.Errorf("Branch = %q, want feat", branch)
	}
}

func TestPersistWindowStateLogPRCursorWritesWhenFresh(t *testing.T) {
	dir := t.TempDir()
	windowstate.SetDirForTest(dir)
	t.Cleanup(func() { windowstate.SetDirForTest("") })
	const w = "@9"
	logPath := filepath.Join(t.TempDir(), "s.jsonl")
	writeLog(t, logPath, prLine(7, prA), false)
	p := ctxPayload(10)
	p.TranscriptPath = &logPath
	persistWindowState(p, w, true) // first push stores cursor and CtxPushedAt

	writeLog(t, logPath, prLine(9, prB), true)
	pr := persistWindowState(p, w, true) // CtxPushedAt fresh, cursor changed
	if pr == nil || int(*pr.Number) != 9 {
		t.Fatalf("pr = %v, want #9", pr)
	}
	var c windowstate.LogPRScan
	_ = windowstate.UpdateMaybe(w, func(ws *windowstate.WindowState) bool { c = ws.LogPR; return false })
	if c.PRNumber != 9 {
		t.Errorf("LogPR = %+v, want #9", c)
	}

	// Unchanged log: PR still returned though the write is skipped.
	pr = persistWindowState(p, w, true)
	if pr == nil || int(*pr.Number) != 9 {
		t.Errorf("pr after skipped write = %v, want #9", pr)
	}
}
