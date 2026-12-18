package hostwatch

import (
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/selfpath"
)

// DefaultMaxPopups bounds concurrent host approval popups; the rest wait in a
// queue (the phone can still answer them meanwhile).
const DefaultMaxPopups = 4

// popupStopGrace is how long a stopped popup process gets to close its popup
// and exit after SIGTERM before it is killed.
const popupStopGrace = 5 * time.Second

// Popup is one running `agentctl host-approval-popup` process.
type Popup interface {
	// Stop asks the process to close its popup and exit without answering.
	Stop()
	// Done is closed when the process has exited.
	Done() <-chan struct{}
}

// SpawnFunc starts the popup process for approval id on host.
type SpawnFunc func(host, id string) (Popup, error)

// errNoSpawnInTests refuses the real spawn from a test binary that did not
// stub Options.Spawn: a test must never open a real tmux popup.
var errNoSpawnInTests = errors.New("hostwatch: Options.Spawn is not stubbed in this test")

// spawnPopupProcess runs `agentctl host-approval-popup --host H --id X` with
// no stdio. The process fetches the approval from the host itself, checks
// its hash, shows the popup and posts the answer.
func spawnPopupProcess(host, id string) (Popup, error) {
	if testing.Testing() {
		return nil, errNoSpawnInTests
	}
	c := exec.Command(selfpath.Path(), "host-approval-popup", "--host", host, "--id", id)
	c.Stdin, c.Stdout, c.Stderr = nil, nil, nil
	if err := c.Start(); err != nil {
		return nil, err
	}
	p := &procPopup{cmd: c, done: make(chan struct{})}
	go func() {
		_ = c.Wait()
		close(p.done)
	}()
	return p, nil
}

type procPopup struct {
	cmd  *exec.Cmd
	done chan struct{}
	once sync.Once
}

func (p *procPopup) Done() <-chan struct{} { return p.done }

// Stop sends SIGTERM (the process closes its popup with `display-popup -C`
// and posts nothing), then kills it if it has not exited after
// popupStopGrace.
func (p *procPopup) Stop() {
	p.once.Do(func() {
		_ = p.cmd.Process.Signal(syscall.SIGTERM)
		go func() {
			t := time.NewTimer(popupStopGrace)
			defer t.Stop()
			select {
			case <-p.done:
			case <-t.C:
				_ = p.cmd.Process.Kill()
			}
		}()
	})
}

// popupKey identifies one host approval.
type popupKey struct{ host, id string }

// popups runs at most max popup processes and queues the rest. Safe for
// concurrent use (one goroutine per host calls it).
type popups struct {
	spawn SpawnFunc
	max   int

	mu      sync.Mutex
	running map[popupKey]Popup
	queue   []popupKey
	closed  bool
	wg      sync.WaitGroup
}

func newPopups(spawn SpawnFunc, limit int) *popups {
	return &popups{spawn: spawn, max: limit, running: map[popupKey]Popup{}}
}

// open shows approval id from host, now or once a slot frees. An approval
// already shown or queued (a reconnect replays the pending ones) is ignored.
func (p *popups) open(host, id string) {
	k := popupKey{host, id}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.running[k] != nil || p.queuedLocked(k) >= 0 {
		return
	}
	if len(p.running) >= p.max {
		logging.Log("hostwatch: %s approval %s queued (%d popups open)", host, id, len(p.running))
		p.queue = append(p.queue, k)
		return
	}
	p.startLocked(k)
}

// resolve ends approval id from host: its popup is stopped (closed without
// an answer) or its queue entry dropped.
func (p *popups) resolve(host, id string) {
	k := popupKey{host, id}
	p.mu.Lock()
	defer p.mu.Unlock()
	if i := p.queuedLocked(k); i >= 0 {
		p.queue = append(p.queue[:i], p.queue[i+1:]...)
	}
	if pp := p.running[k]; pp != nil {
		logging.Log("hostwatch: %s approval %s resolved elsewhere; closing its popup", host, id)
		pp.Stop()
	}
}

func (p *popups) queuedLocked(k popupKey) int {
	for i, q := range p.queue {
		if q == k {
			return i
		}
	}
	return -1
}

// startLocked spawns k's popup and arranges for the next queued one to start
// when it exits.
func (p *popups) startLocked(k popupKey) {
	pp, err := p.spawn(k.host, k.id)
	if err != nil {
		logging.Warn("hostwatch: %s approval %s: starting the popup: %v", k.host, k.id, err)
		return
	}
	logging.Log("hostwatch: %s approval %s: popup started", k.host, k.id)
	p.running[k] = pp
	p.wg.Go(func() {
		<-pp.Done()
		p.finished(k)
	})
}

func (p *popups) finished(k popupKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.running, k)
	for !p.closed && len(p.queue) > 0 && len(p.running) < p.max {
		next := p.queue[0]
		p.queue = p.queue[1:]
		p.startLocked(next)
	}
}

// close stops every popup, drops the queue and waits for the processes.
func (p *popups) close() {
	p.mu.Lock()
	p.closed = true
	p.queue = nil
	for _, pp := range p.running {
		pp.Stop()
	}
	p.mu.Unlock()
	p.wg.Wait()
}
