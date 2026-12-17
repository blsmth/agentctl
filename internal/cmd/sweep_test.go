package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/blsmth/agentctl/internal/cleanup"
	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/reconcile"
	"github.com/blsmth/agentctl/internal/state"
	"github.com/blsmth/agentctl/internal/sweeprun"
	"github.com/blsmth/agentctl/internal/tmux"
	"github.com/blsmth/agentctl/internal/windowstate"
)

func TestResolveSweepSession(t *testing.T) {
	boom := func(string) string { t.Fatal("must not query tmux"); return "" }
	if _, err := resolveSweepSession("", "", boom); !errors.Is(err, errSweepNoTmux) {
		t.Fatalf("outside tmux: err = %v, want errSweepNoTmux", err)
	}
	if got, err := resolveSweepSession("other", "", boom); err != nil || got != "other" {
		t.Fatalf("--session override = %q, %v", got, err)
	}
	if got, err := resolveSweepSession("", "%3", func(p string) string { return "sess-" + p }); err != nil || got != "sess-%3" {
		t.Fatalf("pane session = %q, %v", got, err)
	}
	if _, err := resolveSweepSession("", "%3", func(string) string { return "" }); err == nil {
		t.Fatal("expected error when pane session unresolvable")
	}
}

func TestRunSweepScopingAndRecheck(t *testing.T) {
	states := map[string]windowstate.WindowState{
		"@1": {State: "idle", Done: true},                   // closable, flips to working at recheck
		"@2": {State: "idle", Done: true, Mode: "bare"},     // bare, kept
		"@3": {State: "idle", Done: true},                   // closes
		"@5": {State: "idle", Done: true},                   // self
		"@7": {State: "idle", Done: true, Branch: "feat/x"}, // open PR
	}
	windows := []tmux.WindowInfo{
		{ID: "@1", Name: "a"}, {ID: "@2", Name: "b"}, {ID: "@3", Name: "c"},
		{ID: "@4", Name: "untracked"}, {ID: "@5", Name: "me"}, {ID: "@6", Name: "shell"},
		{ID: "@7", Name: "pr"}, {ID: "@8", Name: "improve~go"},
	}
	reads := 0
	var closed []string
	d := sweepDeps{
		Windows: func() []tmux.WindowInfo { return windows },
		States:  func() map[string]windowstate.WindowState { return states },
		ReadState: func(id string) (windowstate.WindowState, bool) {
			ws, ok := states[id]
			if id == "@1" {
				reads++
				if reads > 1 { // recheck sees it working again
					ws.State = "working"
				}
			}
			return ws, ok
		},
		Capture:   func(string) string { return "" },
		Agent:     func(string) (string, string) { return "", "" },
		DirExists: func(string) bool { return false },
		BranchPR: func(string) cleanup.PRInfo {
			return cleanup.PRInfo{State: cleanup.PROpen, Number: 9, URL: "http://pr/9"}
		},
		CloseWindow: func(id string) error { closed = append(closed, id); return nil },
		Reclaim:     func(*cleanup.Candidate) { t.Fatal("no worktrees here") },
	}
	rep := runSweep(d, "sess", "@5", SweepOptions{DryRun: false})

	if len(closed) != 1 || closed[0] != "@3" {
		t.Fatalf("closed windows = %v, want only @3", closed)
	}
	if len(rep.InProgress) != 1 || rep.InProgress[0].WindowID != "@1" {
		t.Errorf("in progress = %+v, want @1", rep.InProgress)
	}
	if len(rep.Attention) != 2 {
		t.Errorf("attention = %+v, want bare @2 and PR @7", rep.Attention)
	}
	if len(rep.Skipped) != 4 {
		t.Errorf("skipped = %+v, want untracked/self/shell/improve", rep.Skipped)
	}
}

func TestRunSweepDryRunClosesNothing(t *testing.T) {
	d := sweepDeps{
		Windows: func() []tmux.WindowInfo { return []tmux.WindowInfo{{ID: "@1", Name: "a"}} },
		States: func() map[string]windowstate.WindowState {
			return map[string]windowstate.WindowState{"@1": {Done: true}}
		},
		ReadState:   func(string) (windowstate.WindowState, bool) { return windowstate.WindowState{Done: true}, true },
		Capture:     func(string) string { return "" },
		Agent:       func(string) (string, string) { return "", "" },
		DirExists:   func(string) bool { return false },
		CloseWindow: func(string) error { t.Fatal("dry-run closed a window"); return nil },
	}
	rep := runSweep(d, "s", "", SweepOptions{DryRun: true})
	if len(rep.Closed) != 1 {
		t.Fatalf("closed = %+v, want 1 planned", rep.Closed)
	}
}

// A sweep-style close kills the window and leaves its record; the reconcile
// the kill spawns then claims it, firing Gone exactly once for tracked agents
// and never for shell/improve~ windows.
func TestSweepCloseThenReconcileFiresGoneOnce(t *testing.T) {
	windowstate.SetDirForTest(filepath.Join(t.TempDir(), "windows"))
	if err := os.MkdirAll(windowstate.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	recs := map[string]windowstate.WindowState{
		"@3": {State: "idle", Done: true, Instance: "go-engineer:1", AgentName: "go-engineer"},
		"@6": {State: "idle", Done: true, Instance: "shell"},
		"@8": {State: "idle", Done: true, Instance: "improve~go", AgentName: "improve~go"},
	}
	var mu sync.Mutex
	live := []tmux.WindowInfo{{ID: "@3", Name: "c"}, {ID: "@6", Name: "shell"}, {ID: "@8", Name: "improve~go"}}
	for id, ws := range recs {
		if err := windowstate.Write(id, ws); err != nil {
			t.Fatal(err)
		}
	}
	d := sweepDeps{
		Windows:   func() []tmux.WindowInfo { mu.Lock(); defer mu.Unlock(); return append([]tmux.WindowInfo(nil), live...) },
		States:    windowstate.All,
		ReadState: func(id string) (windowstate.WindowState, bool) { ws, ok := recs[id]; return ws, ok },
		Capture:   func(string) string { return "" },
		Agent:     func(string) (string, string) { return "", "" },
		DirExists: func(string) bool { return false },
		CloseWindow: func(id string) error {
			mu.Lock()
			defer mu.Unlock()
			for i, w := range live {
				if w.ID == id {
					live = append(live[:i], live[i+1:]...)
					break
				}
			}
			return nil
		},
	}
	runSweep(d, "sess", "", SweepOptions{})
	if !windowstate.Exists("@3") {
		t.Fatal("sweep removed the record before the Gone claim")
	}

	// Window-unlinked hook and KillWindow's spawn can both run reconcile.
	var handled []string
	var hmu sync.Mutex
	rd := reconcile.Deps{
		RuntimeDir: t.TempDir(),
		List:       func() ([]tmux.WindowInfo, error) { return d.Windows(), nil },
		HasSession: func() bool { return true },
		Handle: func(tr state.Transition, _ config.AgentConfig) {
			hmu.Lock()
			handled = append(handled, tr.WindowID)
			hmu.Unlock()
		},
		AgentConfig: func(string) config.AgentConfig { return config.AgentConfig{} },
	}
	reconcile.Run(rd)
	reconcile.Run(rd)
	if len(handled) != 1 || handled[0] != "@3" {
		t.Fatalf("Gone handlers = %v, want exactly [@3]", handled)
	}
}

func TestCheckSweepSession(t *testing.T) {
	if err := checkSweepSession("gone", func(string) bool { return false }); err == nil {
		t.Fatal("missing session accepted")
	}
	if err := checkSweepSession("here", func(string) bool { return true }); err != nil {
		t.Fatalf("live session: %v", err)
	}
}

func TestCountLiveChildren(t *testing.T) {
	live := func(id, sess, state string) reconcile.LiveWindow {
		return reconcile.LiveWindow{WindowID: "@x", Record: windowstate.WindowState{SpawnedBy: id, SpawnedBySession: sess, State: state}}
	}
	list := func(ws ...reconcile.LiveWindow) func() ([]reconcile.LiveWindow, error) {
		return func() ([]reconcile.LiveWindow, error) { return ws, nil }
	}
	tests := []struct {
		name string
		list func() ([]reconcile.LiveWindow, error)
		sess string
		want int
	}{
		{"every state counts, idle included", list(live("@1", "S", "working"), live("@1", "S", "blocked"), live("@1", "S", "idle")), "S", 3},
		{"cron-scheduled window is not a child", list(reconcile.LiveWindow{WindowID: "@y", Record: windowstate.WindowState{SpawnedBy: "@1", SpawnedBySession: "S", ScheduledBy: "job"}}), "S", 0},
		{"recycled window id (other session) ignored", list(live("@1", "OLD", "working")), "S", 0},
		{"other parent ignored", list(live("@2", "S", "working")), "S", 0},
		{"no parent session id counts nothing", list(live("@1", "", "working")), "", 0},
		{"listing failure keeps the window", func() ([]reconcile.LiveWindow, error) { return nil, errors.New("tmux") }, "S", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := countLiveChildren(tt.list, "@1", tt.sess); got != tt.want {
				t.Errorf("got %d, want %d", got, tt.want)
			}
		})
	}
}

func TestRunSweepIncludeBare(t *testing.T) {
	states := map[string]windowstate.WindowState{
		"@1": {State: "idle", Mode: "bare", TurnCount: 3, SessionID: "S1"},                      // closes
		"@2": {State: "idle", Mode: "bare", TurnCount: 0, SessionID: "S2"},                      // fresh, stays
		"@3": {State: "idle", Mode: "bare", TurnCount: 2, SessionID: "S3"},                      // has live child, stays
		"@4": {State: "idle", Mode: "bare", TurnCount: 2, SessionID: "S4", Branch: "feat/open"}, // open PR, stays
	}
	windows := []tmux.WindowInfo{{ID: "@1", Name: "a"}, {ID: "@2", Name: "b"}, {ID: "@3", Name: "c"}, {ID: "@4", Name: "d"}}
	var closed []string
	d := sweepDeps{
		Windows:   func() []tmux.WindowInfo { return windows },
		States:    func() map[string]windowstate.WindowState { return states },
		ReadState: func(id string) (windowstate.WindowState, bool) { ws, ok := states[id]; return ws, ok },
		Capture:   func(string) string { return "" },
		Agent:     func(string) (string, string) { return "", "" },
		DirExists: func(string) bool { return false },
		BranchPR:  func(string) cleanup.PRInfo { return cleanup.PRInfo{State: cleanup.PROpen, Number: 5, URL: "u"} },
		LiveChildren: func(id, sess string) int {
			if id == "@3" && sess == "S3" {
				return 2
			}
			return 0
		},
		CloseWindow: func(id string) error { closed = append(closed, id); return nil },
		Reclaim:     func(*cleanup.Candidate) { t.Fatal("no worktrees here") },
	}
	// Without include-bare nothing closes.
	rep := runSweep(d, "sess", "@9", SweepOptions{})
	if len(closed) != 0 || len(rep.Attention) != 4 {
		t.Fatalf("no include-bare: closed %v attention %d", closed, len(rep.Attention))
	}
	rep = runSweep(d, "sess", "@9", SweepOptions{IncludeBare: true})
	if len(closed) != 1 || closed[0] != "@1" {
		t.Fatalf("closed = %v, want only @1", closed)
	}
	details := map[string]string{}
	for _, r := range rep.Attention {
		details[r.WindowID] = r.Detail
	}
	if !strings.Contains(details["@2"], "no turn") || !strings.Contains(details["@3"], "2 live child session(s)") || !strings.Contains(details["@4"], "review PR #5") {
		t.Errorf("attention details = %v", details)
	}
}

// An idle improve window closes, unless it has dispatched live children:
// closing it would cascade-kill them.
func TestRunSweepImproveWithLiveChild(t *testing.T) {
	states := map[string]windowstate.WindowState{
		"@1": {State: "idle", Mode: "improve", TurnCount: 2, SessionID: "S1"},
		"@2": {State: "idle", Mode: "improve", TurnCount: 2, SessionID: "S2"},
	}
	windows := []tmux.WindowInfo{{ID: "@1", Name: "improve~a"}, {ID: "@2", Name: "improve~b"}}
	var closed []string
	d := sweepDeps{
		Windows:   func() []tmux.WindowInfo { return windows },
		States:    func() map[string]windowstate.WindowState { return states },
		ReadState: func(id string) (windowstate.WindowState, bool) { ws, ok := states[id]; return ws, ok },
		Capture:   func(string) string { return "" },
		Agent:     func(string) (string, string) { return "", "" },
		DirExists: func(string) bool { return false },
		LiveChildren: func(id, sess string) int {
			if id == "@2" && sess == "S2" {
				return 1
			}
			return 0
		},
		CloseWindow: func(id string) error { closed = append(closed, id); return nil },
		Reclaim:     func(*cleanup.Candidate) { t.Fatal("no worktrees here") },
	}
	rep := runSweep(d, "sess", "@9", SweepOptions{})
	if len(closed) != 1 || closed[0] != "@1" {
		t.Fatalf("closed = %v, want only @1", closed)
	}
	if len(rep.Attention) != 1 || rep.Attention[0].WindowID != "@2" || !strings.Contains(rep.Attention[0].Detail, "1 live child session(s)") {
		t.Errorf("attention = %+v", rep.Attention)
	}
}

func TestDelegateSweep(t *testing.T) {
	root := t.TempDir()
	mk := func(name string) string {
		d := filepath.Join(root, name, ".agentctl")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		return d
	}
	own, other := mk("own"), mk("other")
	link := filepath.Join(root, "link")
	if err := os.Symlink(own, link); err != nil {
		t.Fatal(err)
	}
	groups := []fleet.Group{
		{Session: "agentctl-own", RuntimeDir: own, ProjectDir: filepath.Dir(own)},
		{Session: "agentctl-same", RuntimeDir: own, ProjectDir: filepath.Dir(own)},
		{Session: "agentctl-other", RuntimeDir: other, ProjectDir: filepath.Dir(other)},
		{Session: "agentctl-norun", ProjectDir: "/x"},
		{Session: "agentctl-remote", Host: "box", RuntimeDir: other, ProjectDir: "/remote/p"},
		{Session: "agentctl-gone", RuntimeDir: filepath.Join(root, "gone", ".agentctl")},
	}
	tests := []struct {
		name      string
		session   string
		ownDir    string
		child     bool
		opts      SweepOptions
		wantErr   string
		delegated bool
	}{
		{name: "own session in process", session: "agentctl-own", ownDir: own},
		{name: "same project dir in process", session: "agentctl-same", ownDir: own},
		{name: "symlinked own runtime dir", session: "agentctl-own", ownDir: link},
		{name: "other project", session: "agentctl-other", ownDir: own, delegated: true},
		{name: "other project dry run bare", session: "agentctl-other", ownDir: own, opts: SweepOptions{DryRun: true, IncludeBare: true}, delegated: true},
		{name: "child never re-execs", session: "agentctl-other", ownDir: own, child: true, wantErr: "pinned runtime dir"},
		{name: "child own session in process", session: "agentctl-own", ownDir: own, child: true},
		{name: "hub", session: "agentctl-hub", ownDir: own, wantErr: "hub"},
		{name: "hub view", session: "agentctl-hubview-3", ownDir: own, wantErr: "hub"},
		{name: "unknown", session: "nope", ownDir: own, wantErr: "not a known"},
		{name: "remote group", session: "agentctl-remote", ownDir: own, wantErr: "runs on host box"},
		{name: "runtime dir missing", session: "agentctl-gone", ownDir: own, wantErr: "no runtime dir"},
		{name: "no runtime dir", session: "agentctl-norun", ownDir: own, wantErr: "not a known"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []sweeprun.Target
			var gotDry []bool
			run := func(_ context.Context, tg sweeprun.Target, dry bool) (sweeprun.Report, error) {
				got, gotDry = append(got, tg), append(gotDry, dry)
				return sweeprun.Report{Session: tg.Session, DryRun: dry}, nil
			}
			rep, delegated, err := delegateSweep(t.Context(), sweepDelegation{
				Session: tt.session, OwnRuntimeDir: tt.ownDir, IsChild: tt.child,
				Load: func() ([]fleet.Group, error) { return groups, nil }, Run: run,
			}, tt.opts)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				if len(got) != 0 {
					t.Fatalf("seam called on error: %v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if delegated != tt.delegated || (len(got) == 1) != tt.delegated {
				t.Fatalf("delegated = %v, seam calls = %d, want delegated %v", delegated, len(got), tt.delegated)
			}
			if !tt.delegated {
				return
			}
			want := sweeprun.Target{Session: tt.session, RuntimeDir: other, ProjectDir: filepath.Dir(other), IncludeBare: tt.opts.IncludeBare}
			if got[0] != want || gotDry[0] != tt.opts.DryRun || rep.Session != tt.session {
				t.Errorf("target = %+v dry=%v rep=%+v, want %+v dry=%v", got[0], gotDry[0], rep, want, tt.opts.DryRun)
			}
		})
	}
}

// The window running sweep is never closed, even when it lives in the target
// session (the child inherits TMUX_PANE, so selfID resolves there).
func TestRunSweepKeepsCallerWindow(t *testing.T) {
	states := map[string]windowstate.WindowState{"@1": {State: "idle", Done: true}, "@2": {State: "idle", Done: true}}
	var closed []string
	d := sweepDeps{
		Windows:     func() []tmux.WindowInfo { return []tmux.WindowInfo{{ID: "@1", Name: "me"}, {ID: "@2", Name: "x"}} },
		States:      func() map[string]windowstate.WindowState { return states },
		ReadState:   func(id string) (windowstate.WindowState, bool) { return states[id], true },
		Capture:     func(string) string { return "" },
		Agent:       func(string) (string, string) { return "", "" },
		DirExists:   func(string) bool { return false },
		CloseWindow: func(id string) error { closed = append(closed, id); return nil },
	}
	runSweep(d, "agentctl-other", "@1", SweepOptions{})
	if len(closed) != 1 || closed[0] != "@2" {
		t.Fatalf("closed = %v, want only @2", closed)
	}
}

func TestIsOwnSweepSession(t *testing.T) {
	paneSession := func(p string) string {
		if p == "%1" {
			return "work"
		}
		return ""
	}
	tests := []struct {
		name, session, pane string
		want                bool
	}{
		{"own session", "work", "%1", true},
		{"other session", "agentctl-other", "%1", false},
		{"no pane", "work", "", false},
		{"unknown pane", "work", "%2", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isOwnSweepSession(tc.session, tc.pane, paneSession); got != tc.want {
				t.Errorf("got %v", got)
			}
		})
	}
}

func TestDelegateSweepUnknownExplicitSessionStillErrors(t *testing.T) {
	_, delegated, err := delegateSweep(t.Context(), sweepDelegation{
		Session: "stranger", OwnRuntimeDir: t.TempDir(),
		Load: func() ([]fleet.Group, error) { return nil, nil },
		Run: func(context.Context, sweeprun.Target, bool) (sweeprun.Report, error) {
			t.Error("must not run")
			return sweeprun.Report{}, nil
		},
	}, SweepOptions{})
	if delegated || err == nil || !strings.Contains(err.Error(), "not a known agentctl project session") {
		t.Errorf("delegated=%v err=%v", delegated, err)
	}
}

func TestPrintSweepReportShowsNotes(t *testing.T) {
	rep := sweepReport{Session: "s", DryRun: true, Notes: []string{heuristicOnlyNote, "warning: gh unavailable"}}
	out := captureStdout(t, func() { printSweepReport(rep, false) })
	for _, n := range rep.Notes {
		if !strings.Contains(out, n) {
			t.Errorf("text output lacks note %q:\n%s", n, out)
		}
	}
	js := captureStdout(t, func() { printSweepReport(rep, true) })
	if !strings.Contains(js, `"notes"`) || !strings.Contains(js, "heuristic only") {
		t.Errorf("json output lacks notes:\n%s", js)
	}
}
