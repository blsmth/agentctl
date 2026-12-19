package hostwatch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/notify"
	"github.com/blsmth/agentctl/internal/remoteapproval"
)

// fakePopup is a stubbed popup process: Stop ends it.
type fakePopup struct {
	done    chan struct{}
	once    sync.Once
	stopped bool
	mu      sync.Mutex
}

func (p *fakePopup) Stop() {
	p.mu.Lock()
	p.stopped = true
	p.mu.Unlock()
	p.exit()
}

func (p *fakePopup) exit() { p.once.Do(func() { close(p.done) }) }

func (p *fakePopup) Done() <-chan struct{} { return p.done }

func (p *fakePopup) wasStopped() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopped
}

// fakeSpawner records every popup it starts.
type fakeSpawner struct {
	mu     sync.Mutex
	spawns []popupKey
	procs  map[popupKey]*fakePopup
}

func newFakeSpawner() *fakeSpawner { return &fakeSpawner{procs: map[popupKey]*fakePopup{}} }

func (f *fakeSpawner) spawn(host, id string) (Popup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := popupKey{host, id}
	p := &fakePopup{done: make(chan struct{})}
	f.spawns = append(f.spawns, k)
	f.procs[k] = p
	return p, nil
}

func (f *fakeSpawner) started() []popupKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.spawns)
}

func (f *fakeSpawner) proc(id string) *fakePopup {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.procs[popupKey{"homelab", id}]
}

// approvalFor is a host approval whose payload hash is right.
func approvalFor(id string) hosts.Approval {
	a := hosts.Approval{
		ID: id, Kind: remoteapproval.KindBash, AskingAgent: "go-engineer", Session: "agentctl-proj",
		WindowID: "@3", Command: "rm -rf build", Deadline: time.Now().Add(time.Minute).UTC().Format(time.RFC3339),
	}
	a.PayloadSHA256 = a.Hash()
	return a
}

func approvalID(n int) string { return fmt.Sprintf("%032x", n) }

// remoteEnv runs a Watcher on one host fed by a fake stream.
type remoteEnv struct {
	dir    string
	store  *hosts.Store
	fs     *fakeStream
	spawn  *fakeSpawner
	cfg    config.RemoteHostsConfig
	cfgMu  sync.Mutex
	alerts []notify.Options
	alMu   sync.Mutex
	cancel context.CancelFunc
	w      *Watcher
	done   chan struct{}
}

func newRemoteEnv(t *testing.T, scopes ...string) *remoteEnv {
	t.Helper()
	dir := t.TempDir()
	e := &remoteEnv{dir: dir, store: hosts.NewStore(dir), spawn: newFakeSpawner()}
	h := hosts.Host{Name: "homelab", URL: "https://127.0.0.1:1", ControllerID: "c-homelab", Token: "tok", Scopes: scopes, PairedAt: time.Now()}
	if err := e.store.Save(h); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *remoteEnv) config() config.RemoteHostsConfig {
	e.cfgMu.Lock()
	defer e.cfgMu.Unlock()
	return e.cfg
}

func (e *remoteEnv) alert(o notify.Options) {
	e.alMu.Lock()
	defer e.alMu.Unlock()
	e.alerts = append(e.alerts, o)
}

func (e *remoteEnv) alertCount() int {
	e.alMu.Lock()
	defer e.alMu.Unlock()
	return len(e.alerts)
}

// start runs a new Watcher (a serve start) with local's hooks.
func (e *remoteEnv) start(t *testing.T, local Local, tweak func(*Options)) {
	t.Helper()
	e.fs = newFakeStream()
	opts := Options{
		Store: e.store, StateDir: e.dir,
		Dial:   func(hosts.Host) (Streamer, error) { return e.fs, nil },
		Spawn:  e.spawn.spawn,
		Alert:  e.alert,
		Config: e.config,
	}
	if tweak != nil {
		tweak(&opts)
	}
	w := New(opts)
	w.SetLocal(local)
	e.w = w
	ctx, cancel := context.WithCancel(t.Context())
	e.cancel, e.done = cancel, make(chan struct{})
	go func() { w.Run(ctx); close(e.done) }()
	e.fs.ch <- hosts.Event{Type: hosts.EventConnected}
}

// stop ends the Watcher (serve stopping, the laptop going to sleep).
func (e *remoteEnv) stop() {
	e.cancel()
	<-e.done
}

func TestApprovalPopups(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newRemoteEnv(t, hosts.ScopeRead, hosts.ScopeApprove)
		e.start(t, Local{}, func(o *Options) { o.MaxPopups = 2 })
		defer e.stop()

		a1 := approvalFor(approvalID(1))
		e.fs.ch <- dataEvent(t, "approval", a1)
		synctest.Wait()
		if got := e.spawn.started(); len(got) != 1 || got[0] != (popupKey{"homelab", a1.ID}) {
			t.Fatalf("spawns = %v", got)
		}

		// A reconnect replays pending approvals: no second popup.
		e.fs.ch <- dataEvent(t, "approval", a1)
		synctest.Wait()
		if n := len(e.spawn.started()); n != 1 {
			t.Fatalf("replayed approval spawned again: %d", n)
		}

		// Build skew: the host's hash is not what this machine computes.
		skew := approvalFor(approvalID(2))
		skew.Command += " --and-more"
		e.fs.ch <- dataEvent(t, "approval", skew)
		synctest.Wait()
		if n := len(e.spawn.started()); n != 1 {
			t.Fatalf("hash mismatch opened a popup: %v", e.spawn.started())
		}

		// Resolved elsewhere: the popup is stopped (closed, no answer).
		e.fs.ch <- dataEvent(t, "approval_resolved", hosts.ApprovalResolved{ID: a1.ID, Outcome: "answered"})
		synctest.Wait()
		if !e.spawn.proc(a1.ID).wasStopped() {
			t.Fatal("approval_resolved did not stop the popup")
		}

		// At most MaxPopups at once; the rest queue and start as slots free.
		for i := 3; i <= 5; i++ {
			e.fs.ch <- dataEvent(t, "approval", approvalFor(approvalID(i)))
		}
		synctest.Wait()
		if n := len(e.spawn.started()); n != 3 {
			t.Fatalf("spawns = %v, want a1 plus two", e.spawn.started())
		}
		// A queued approval resolved elsewhere never opens.
		e.fs.ch <- dataEvent(t, "approval_resolved", hosts.ApprovalResolved{ID: approvalID(5)})
		synctest.Wait()
		e.spawn.proc(approvalID(3)).exit() // answered in the popup
		synctest.Wait()
		got := e.spawn.started()
		if len(got) != 3 || slices.Contains(got, popupKey{"homelab", approvalID(5)}) {
			t.Fatalf("spawns = %v", got)
		}
		e.fs.ch <- dataEvent(t, "approval", approvalFor(approvalID(6)))
		synctest.Wait()
		if got := e.spawn.started(); len(got) != 4 || got[3].id != approvalID(6) {
			t.Fatalf("spawns = %v", got)
		}
	})
}

func TestApprovalPopupsSkipped(t *testing.T) {
	for _, tc := range []struct {
		name   string
		scopes []string
		off    bool
	}{
		{"no approve scope", []string{hosts.ScopeRead, hosts.ScopeAct}, false},
		{"approval_popups off", []string{hosts.ScopeRead, hosts.ScopeApprove}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newRemoteEnv(t, tc.scopes...)
				if tc.off {
					e.cfg.ApprovalPopups = new(false)
				}
				e.start(t, Local{}, nil)
				defer e.stop()
				e.fs.ch <- dataEvent(t, "approval", approvalFor(approvalID(1)))
				synctest.Wait()
				if got := e.spawn.started(); len(got) != 0 {
					t.Fatalf("spawned %v", got)
				}
			})
		})
	}
}

// The real spawn is refused in a test binary that forgot to stub it.
func TestSpawnRefusedInTests(t *testing.T) {
	if _, err := spawnPopupProcess("homelab", approvalID(1)); !errors.Is(err, errNoSpawnInTests) {
		t.Fatalf("err = %v", err)
	}
}

// fakeDeliver records notices and answers with the next queued error.
type fakeDeliver struct {
	mu   sync.Mutex
	got  []string
	errs []error
}

func (f *fakeDeliver) deliver(window, session, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, window+"|"+session+"|"+text)
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return err
	}
	return nil
}

func (f *fakeDeliver) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.got)
}

// child is a remote window this machine dispatched from @5.
func child(state string, since time.Time) fleet.Window {
	w := win("@12", state)
	w.Issue, w.Handle = 42, "a3f9"
	w.StateSince = since.UTC().Format(time.RFC3339)
	w.Launch = "started"
	w.RemoteParent = fleet.RemoteParent{ControllerID: "c-homelab", Window: "@5", SessionID: "parent-sess", Agent: "lead"}
	return w
}

func snapshot(t *testing.T, ws ...fleet.Window) hosts.Event {
	t.Helper()
	return dataEvent(t, "fleet", hosts.FleetBody{Groups: []hosts.Group{{Session: "agentctl-proj", Project: "proj", Windows: ws}}})
}

func TestCompletionNoticeOnceAcrossReconnects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newRemoteEnv(t, hosts.ScopeRead)
		d := &fakeDeliver{}
		e.start(t, Local{Deliver: d.deliver}, nil)

		t0 := time.Now()
		e.fs.ch <- snapshot(t, child("working", t0))
		settle()
		if n := len(d.calls()); n != 0 {
			t.Fatalf("a working child was announced: %v", d.calls())
		}

		done := child("idle", t0.Add(time.Minute))
		done.Done, done.Recap = true, "added \x1b]0;pwned\x07the flag"
		done.PRURL = "https://github.com/o/r/pull/7"
		e.fs.ch <- dataEvent(t, "window", done)
		settle()
		want := "@5|parent-sess|[agentctl] homelab:@12 go-engineer (issue #42) is done: added the flag; PR https://github.com/o/r/pull/7. agentctl status peek homelab:@12"
		if got := d.calls(); len(got) != 1 || got[0] != want {
			t.Fatalf("notices = %q\nwant %q", got, want)
		}
		// The same row again (a debounced re-send, a ping): no repeat.
		e.fs.ch <- dataEvent(t, "window", done)
		time.Sleep(DefaultNoticeRetry)
		settle()
		if n := len(d.calls()); n != 1 {
			t.Fatalf("repeated: %v", d.calls())
		}

		// The laptop sleeps; serve restarts and the host replays its fleet.
		e.stop()
		time.Sleep(time.Hour)
		e.start(t, Local{Deliver: d.deliver}, nil)
		e.fs.ch <- snapshot(t, done)
		settle()
		if n := len(d.calls()); n != 1 {
			t.Fatalf("redelivered after a restart: %v", d.calls())
		}

		// Without the fleet cache (lost, or never written before the stop)
		// the done row is first seen again: the notices ledger alone keeps
		// it from repeating.
		e.stop()
		if err := os.Remove(hosts.CachePath(e.dir, "homelab")); err != nil {
			t.Fatal(err)
		}
		e.start(t, Local{Deliver: d.deliver}, nil)
		e.fs.ch <- snapshot(t, done)
		settle()
		if n := len(d.calls()); n != 1 {
			t.Fatalf("redelivered without the cache: %v", d.calls())
		}

		// While it slept again the worker took a follow-up and went idle:
		// a new spell (state_since moved), announced once on reconnect.
		e.stop()
		e.start(t, Local{Deliver: d.deliver}, nil)
		again := child("idle", time.Now())
		e.fs.ch <- snapshot(t, again)
		settle()
		e.fs.ch <- snapshot(t, again)
		settle()
		if got := d.calls(); len(got) != 2 || !strings.Contains(got[1], "is idle") {
			t.Fatalf("notices = %q", got)
		}
		e.stop()
	})
}

func TestCompletionNoticeRetryAndDrop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newRemoteEnv(t, hosts.ScopeRead)
		// Busy behind a dialog, then delivered.
		d := &fakeDeliver{errs: []error{errors.New("a dialog is open")}}
		e.start(t, Local{Deliver: d.deliver}, nil)
		defer e.stop()
		t0 := time.Now()
		e.fs.ch <- snapshot(t, child("working", t0))
		e.fs.ch <- dataEvent(t, "window", child("idle", t0.Add(time.Second)))
		settle()
		if n := len(d.calls()); n != 1 {
			t.Fatalf("first attempt: %v", d.calls())
		}
		time.Sleep(DefaultNoticeRetry)
		synctest.Wait()
		if n := len(d.calls()); n != 2 {
			t.Fatalf("not retried: %v", d.calls())
		}
		time.Sleep(DefaultNoticeRetry)
		synctest.Wait()
		if n := len(d.calls()); n != 2 {
			t.Fatalf("delivered notice retried: %v", d.calls())
		}

		// The parent now runs another session: dropped, never retried.
		d.mu.Lock()
		d.errs = []error{fmt.Errorf("%w: session changed", ErrNoticeUndeliverable)}
		d.mu.Unlock()
		e.fs.ch <- dataEvent(t, "window", child("working", t0.Add(2*time.Second)))
		e.fs.ch <- dataEvent(t, "window", child("idle", t0.Add(3*time.Second)))
		settle()
		time.Sleep(3 * DefaultNoticeRetry)
		synctest.Wait()
		if n := len(d.calls()); n != 3 {
			t.Fatalf("undeliverable notice retried: %v", d.calls())
		}
	})
}

func TestCompletionNoticeOnlyForOwnChildren(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*fleet.Window)
		off  bool
	}{
		{"another controller", func(w *fleet.Window) { w.RemoteParent.ControllerID = "c-other" }, false},
		{"no remote parent", func(w *fleet.Window) { w.RemoteParent = fleet.RemoteParent{} }, false},
		{"no parent session", func(w *fleet.Window) { w.RemoteParent.SessionID = "" }, false},
		{"completion_notices off", func(*fleet.Window) {}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newRemoteEnv(t, hosts.ScopeRead)
				if tc.off {
					e.cfg.CompletionNotices = new(false)
				}
				d := &fakeDeliver{}
				e.start(t, Local{Deliver: d.deliver}, nil)
				defer e.stop()
				a, b := child("working", time.Now()), child("idle", time.Now().Add(time.Second))
				tc.edit(&a)
				tc.edit(&b)
				e.fs.ch <- snapshot(t, a)
				e.fs.ch <- dataEvent(t, "window", b)
				settle()
				if got := d.calls(); len(got) != 0 {
					t.Fatalf("notices = %q", got)
				}
			})
		})
	}
}

func TestBlockedAlert(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newRemoteEnv(t, hosts.ScopeRead)
		e.start(t, Local{}, nil)
		defer e.stop()
		e.fs.ch <- snapshot(t, win("@12", "working"))
		settle()
		blocked := win("@12", "blocked")
		blocked.PendingTool, blocked.PendingToolDetail = "Bash", "make \x1b[31mdeploy"
		e.fs.ch <- dataEvent(t, "window", blocked)
		e.fs.ch <- dataEvent(t, "window", blocked) // still blocked: one alert
		settle()
		e.alMu.Lock()
		got := slices.Clone(e.alerts)
		e.alMu.Unlock()
		if len(got) != 1 {
			t.Fatalf("alerts = %+v", got)
		}
		if got[0].Subtitle != "homelab" || got[0].Message != "Bash: make deploy" || got[0].Title != "go-engineer needs input" {
			t.Fatalf("alert = %+v", got[0])
		}

		e.cfgMu.Lock()
		e.cfg.Notify = new(false)
		e.cfgMu.Unlock()
		e.fs.ch <- dataEvent(t, "window", win("@12", "working"))
		e.fs.ch <- dataEvent(t, "window", blocked)
		settle()
		if n := e.alertCount(); n != 1 {
			t.Fatalf("remote_hosts.notify off still alerted: %d", n)
		}
	})
}

// presenceStream is a fake stream that also takes presence reports.
type presenceStream struct {
	*fakeStream
	mu      sync.Mutex
	reports []bool
	err     error
}

func (p *presenceStream) ReportPresence(_ context.Context, active bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reports = append(p.reports, active)
	return p.err
}

func (p *presenceStream) got() []bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.reports)
}

func TestPresenceReports(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want []bool
	}{
		{"reports every interval", nil, []bool{true, false, true}},
		{"older host without the route", &hosts.APIError{Status: http.StatusNotFound}, []bool{true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				store := hosts.NewStore(dir)
				if err := store.Save(hosts.Host{Name: "homelab", URL: "https://127.0.0.1:1", ControllerID: "c", Token: "t", Scopes: []string{hosts.ScopeRead}, PairedAt: time.Now()}); err != nil {
					t.Fatal(err)
				}
				ps := &presenceStream{fakeStream: newFakeStream(), err: tc.err}
				w := New(Options{Store: store, StateDir: dir, Dial: func(hosts.Host) (Streamer, error) { return ps, nil }, Spawn: newFakeSpawner().spawn})
				var mu sync.Mutex
				active := true
				w.SetLocal(Local{LaptopActive: func() bool {
					mu.Lock()
					defer mu.Unlock()
					v := active
					active = !active
					return v
				}})
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() { w.Run(ctx); close(done) }()
				synctest.Wait()
				time.Sleep(2*DefaultPresenceEvery + time.Second)
				synctest.Wait()
				cancel()
				<-done
				if got := ps.got(); !slices.Equal(got, tc.want) {
					t.Fatalf("reports = %v, want %v", got, tc.want)
				}
			})
		})
	}
}

func TestNoticeDue(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	mk := func(state string, done bool, launch, since string) fleet.Window {
		return fleet.Window{WindowID: "@1", State: state, Done: done, Launch: launch, StateSince: since}
	}
	for _, tc := range []struct {
		name     string
		prev     fleet.Window
		had      bool
		cur      fleet.Window
		wantKind string
	}{
		{"working to idle", mk("working", false, "started", at(-time.Hour)), true, mk("idle", false, "started", at(0)), noticeIdle},
		{"working to done", mk("working", false, "started", at(-time.Hour)), true, mk("idle", true, "started", at(0)), noticeDone},
		{"idle to done", mk("idle", false, "started", at(0)), true, mk("idle", true, "started", at(0)), noticeDone},
		{"same idle spell", mk("idle", false, "started", at(0)), true, mk("idle", false, "started", at(0)), ""},
		{"new idle spell", mk("idle", false, "started", at(-time.Hour)), true, mk("idle", false, "started", at(0)), noticeIdle},
		{"launch failed", mk("", false, "pending", ""), true, mk("", false, "failed", ""), noticeFailed},
		{"still launching", mk("", false, "pending", ""), true, mk("idle", false, "pending", at(0)), ""},
		{"working", mk("idle", false, "started", at(-time.Hour)), true, mk("working", false, "started", at(0)), ""},
		{"blocked", mk("working", false, "started", at(-time.Hour)), true, mk("blocked", false, "started", at(0)), ""},
		{"first seen idle", fleet.Window{}, false, mk("idle", false, "started", at(-time.Minute)), ""},
		{"first seen done recently", fleet.Window{}, false, mk("idle", true, "started", at(-time.Hour)), noticeDone},
		{"first seen done long ago", fleet.Window{}, false, mk("idle", true, "started", at(-48*time.Hour)), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := noticeDue(tc.prev, tc.had, tc.cur, now); got != tc.wantKind {
				t.Errorf("noticeDue = %q, want %q", got, tc.wantKind)
			}
		})
	}
}

func TestNoticeText(t *testing.T) {
	for _, tc := range []struct {
		name string
		w    fleet.Window
		kind string
		want string
	}{
		{
			"failed launch", fleet.Window{WindowID: "@3", Agent: "go-engineer", LaunchError: "claude: not found\nexit 1"}, noticeFailed,
			"[agentctl] homelab:@3 go-engineer failed to launch: claude: not found exit 1. agentctl status peek homelab:@3",
		},
		{
			"idle review, no recap", fleet.Window{WindowID: "@3", Agent: "code-reviewer", ReviewPR: 9}, noticeIdle,
			"[agentctl] homelab:@3 code-reviewer (review of PR #9) is idle. agentctl status peek homelab:@3",
		},
		{
			"non-https PR link dropped", fleet.Window{WindowID: "@3", Agent: "x", PRURL: "javascript:alert(1)"}, noticeDone,
			"[agentctl] homelab:@3 x is done. agentctl status peek homelab:@3",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := noticeText("homelab", tc.w, tc.kind); got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}
