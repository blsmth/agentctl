package reconcile

import (
	"errors"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/metrics/events"
	"github.com/blsmth/agentctl/internal/registry"
	"github.com/blsmth/agentctl/internal/windowstate"
)

func TestHousekeepStampsEachSweep(t *testing.T) {
	var reaps, uploads, logs int
	var protected []string
	now := time.Now()
	d := HousekeepingDeps{
		RuntimeDir:   t.TempDir(),
		Now:          func() time.Time { return now },
		ReapOrphans:  func() { reaps++ },
		PruneUploads: func(time.Time) (int, error) { uploads++; return 0, nil },
		PruneSessionLogs: func(p []string) (int, error) {
			logs++
			protected = p
			return 0, errors.New("ignored")
		},
		Records: func() map[string]windowstate.WindowState {
			return map[string]windowstate.WindowState{"@1": {SessionID: "s1"}}
		},
		SessionLogDir: func() string { return "/logs" },
	}
	Housekeep(d)
	now = now.Add(time.Minute) // janitor cadence: reap again, sweeps still stamped
	Housekeep(d)
	if reaps != 2 || uploads != 1 || logs != 1 {
		t.Fatalf("reaps=%d uploads=%d logs=%d, want 2/1/1", reaps, uploads, logs)
	}
	if len(protected) != 1 || protected[0] != "/logs/s1.log" {
		t.Errorf("protected = %v", protected)
	}
	now = now.Add(PruneInterval)
	Housekeep(d)
	if uploads != 2 || logs != 2 {
		t.Fatalf("after interval uploads=%d logs=%d, want 2/2", uploads, logs)
	}
}

func TestHousekeepNoRuntimeDir(t *testing.T) {
	called := false
	Housekeep(HousekeepingDeps{Now: time.Now, ReapOrphans: func() { called = true }})
	if called {
		t.Fatal("Housekeep ran without a runtime dir")
	}
}

func TestHousekeepPrunesEventFiles(t *testing.T) {
	rt := t.TempDir()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	old := events.Append(rt, events.Event{TS: now.AddDate(0, 0, -10), WindowID: "@1", Agent: "a", From: "idle", To: "working"})
	cur := events.Append(rt, events.Event{TS: now, WindowID: "@1", Agent: "a", From: "working", To: "idle"})
	if old != nil || cur != nil {
		t.Fatalf("append: %v %v", old, cur)
	}
	if n := len(events.Files(rt)); n != 2 {
		t.Fatalf("setup: %d files, want 2", n)
	}
	d := DefaultHousekeepingDeps(rt)
	d.Now = func() time.Time { return now }
	d.ReapOrphans = nil
	d.SnapshotAgents = nil
	d.PruneSessionLogs = nil
	Housekeep(d)
	if n := len(events.Files(rt)); n != 1 {
		t.Fatalf("after housekeeping: %d files, want 1", n)
	}
}

func TestHousekeepPrunesUploadsOnce(t *testing.T) {
	var n int
	now := time.Now()
	d := HousekeepingDeps{
		RuntimeDir:   t.TempDir(),
		Now:          func() time.Time { return now },
		PruneUploads: func(time.Time) (int, error) { n++; return 1, nil },
	}
	Housekeep(d)
	Housekeep(d)
	if n != 1 {
		t.Fatalf("PruneUploads ran %d times within the interval, want 1", n)
	}
}

func TestHousekeepBackfillsTitlesOncePerInterval(t *testing.T) {
	var n int
	now := time.Now()
	d := HousekeepingDeps{
		RuntimeDir:     t.TempDir(),
		Now:            func() time.Time { return now },
		BackfillTitles: func(time.Time) { n++ },
	}
	Housekeep(d)
	now = now.Add(time.Minute)
	Housekeep(d) // double run within the interval
	if n != 1 {
		t.Fatalf("BackfillTitles ran %d times within the interval, want 1", n)
	}
	now = now.Add(TitleBackfillInterval)
	Housekeep(d)
	if n != 2 {
		t.Fatalf("BackfillTitles ran %d times after the interval, want 2", n)
	}
}

func TestHousekeepPrunesLLMUsageOncePerDay(t *testing.T) {
	var prunes int
	now := time.Now()
	d := HousekeepingDeps{
		RuntimeDir:    t.TempDir(),
		Now:           func() time.Time { return now },
		PruneLLMUsage: func(time.Time) (int, error) { prunes++; return 1, nil },
	}
	Housekeep(d)
	now = now.Add(time.Hour)
	Housekeep(d)
	if prunes != 1 {
		t.Fatalf("prunes = %d after an hour, want 1", prunes)
	}
	now = now.Add(LLMUsagePruneInterval)
	Housekeep(d)
	if prunes != 2 {
		t.Fatalf("prunes = %d after a day, want 2", prunes)
	}
}

func TestHousekeepPrunesClosedLedgerOncePerDay(t *testing.T) {
	var prunes int
	now := time.Now()
	d := HousekeepingDeps{
		RuntimeDir:  t.TempDir(),
		Now:         func() time.Time { return now },
		PruneClosed: func(time.Time) (int, error) { prunes++; return 1, nil },
	}
	Housekeep(d)
	now = now.Add(time.Hour)
	Housekeep(d)
	if prunes != 1 {
		t.Fatalf("prunes = %d after an hour, want 1", prunes)
	}
	now = now.Add(LLMUsagePruneInterval)
	Housekeep(d)
	if prunes != 2 {
		t.Fatalf("prunes = %d after a day, want 2", prunes)
	}
}

func TestHousekeepPrunesLaunchDirDaily(t *testing.T) {
	calls := 0
	now := time.Now()
	d := HousekeepingDeps{
		RuntimeDir:  t.TempDir(),
		Now:         func() time.Time { return now },
		PruneLaunch: func(time.Time) (int, error) { calls++; return 2, nil },
	}
	Housekeep(d)
	now = now.Add(time.Hour)
	Housekeep(d)
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 within a day", calls)
	}
	now = now.Add(LLMUsagePruneInterval)
	Housekeep(d)
	if calls != 2 {
		t.Fatalf("calls = %d, want 2 after a day", calls)
	}
}

func TestHousekeepSnapshotsAgentsRateLimited(t *testing.T) {
	var snaps int
	now := time.Now()
	d := HousekeepingDeps{
		RuntimeDir:     t.TempDir(),
		Now:            func() time.Time { return now },
		SnapshotAgents: func(time.Time) bool { snaps++; return true },
	}
	Housekeep(d)
	now = now.Add(time.Minute)
	Housekeep(d)
	if snaps != 1 {
		t.Fatalf("snapshots within the interval = %d, want 1", snaps)
	}
	now = now.Add(AgentHistoryInterval)
	Housekeep(d)
	if snaps != 2 {
		t.Fatalf("snapshots after the interval = %d, want 2", snaps)
	}
}

func TestHousekeepPrunesImproveRunsDaily(t *testing.T) {
	calls := 0
	now := time.Now()
	d := HousekeepingDeps{
		RuntimeDir:   t.TempDir(),
		Now:          func() time.Time { return now },
		PruneImprove: func(time.Time) (int, error) { calls++; return 1, nil },
	}
	Housekeep(d)
	now = now.Add(time.Hour)
	Housekeep(d)
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 within a day", calls)
	}
	now = now.Add(LLMUsagePruneInterval)
	Housekeep(d)
	if calls != 2 {
		t.Fatalf("calls = %d, want 2 after a day", calls)
	}
}

func TestHousekeepRetriesFailedAgentSnapshot(t *testing.T) {
	var snaps int
	ok := false
	now := time.Now()
	d := HousekeepingDeps{
		RuntimeDir:     t.TempDir(),
		Now:            func() time.Time { return now },
		SnapshotAgents: func(time.Time) bool { snaps++; return ok },
	}
	Housekeep(d)
	now = now.Add(time.Minute)
	Housekeep(d)
	if snaps != 2 {
		t.Fatalf("snapshots after a failure = %d, want a retry (2)", snaps)
	}
	ok = true
	now = now.Add(time.Minute)
	Housekeep(d)
	now = now.Add(time.Minute)
	Housekeep(d)
	if snaps != 3 {
		t.Fatalf("snapshots after success = %d, want 3", snaps)
	}
}

func TestHousekeepRegistersSession(t *testing.T) {
	tests := []struct {
		name         string
		existing     *registry.Entry
		live         bool
		wantRegister bool
		wantProbe    bool
	}{
		{name: "missing entry, live session", live: true, wantRegister: true, wantProbe: true},
		{name: "missing entry, has-session fails", live: false, wantRegister: false, wantProbe: true},
		{
			name:      "entry present: no tmux probe, no rewrite",
			existing:  &registry.Entry{SessionName: "agentctl-p", StartedAt: 1},
			live:      true,
			wantProbe: false,
		},
		{
			name:         "entry for another runtime dir",
			existing:     &registry.Entry{SessionName: "agentctl-p", RuntimeDir: "/elsewhere/.agentctl"},
			live:         true,
			wantRegister: true,
			wantProbe:    true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registry.SetDirForTest(t.TempDir())
			t.Cleanup(func() { registry.SetDirForTest("") })
			rt := t.TempDir()
			if tt.existing != nil {
				e := *tt.existing
				if e.RuntimeDir == "" {
					e.RuntimeDir = rt
				}
				if err := registry.Register(e); err != nil {
					t.Fatal(err)
				}
			}
			var probed, registered bool
			Housekeep(HousekeepingDeps{
				RuntimeDir:      rt,
				Now:             time.Now,
				Session:         "agentctl-p",
				SessionLive:     func() bool { probed = true; return tt.live },
				RegisterSession: func() { registered = true },
			})
			if probed != tt.wantProbe || registered != tt.wantRegister {
				t.Fatalf("probed=%v registered=%v, want %v/%v", probed, registered, tt.wantProbe, tt.wantRegister)
			}
		})
	}
}
