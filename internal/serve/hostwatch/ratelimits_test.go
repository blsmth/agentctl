package hostwatch

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/ratelimit"
)

// rateStream is a Streamer that also swaps plan usage.
type rateStream struct {
	*fakeStream
	theirs []ratelimit.AccountLimits
	getErr error

	mu     sync.Mutex
	gets   int
	pushed [][]ratelimit.AccountLimits
}

func (r *rateStream) Ratelimits(context.Context) ([]ratelimit.AccountLimits, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gets++
	return r.theirs, r.getErr
}

func (r *rateStream) PushRatelimits(_ context.Context, a []ratelimit.AccountLimits) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pushed = append(r.pushed, a)
	return nil
}

func TestRatelimitExchange(t *testing.T) {
	for _, tc := range []struct {
		name       string
		scopes     []string
		getErr     error
		wantStored int
		wantPushed int
	}{
		{"read and act: both ways", []string{hosts.ScopeRead, hosts.ScopeAct}, nil, 2, 2},
		{"read only: no push", []string{hosts.ScopeRead}, nil, 2, 0},
		{"older host without the route: asked once", []string{hosts.ScopeRead, hosts.ScopeAct}, &hosts.APIError{Status: http.StatusNotFound}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				store := hosts.NewStore(dir)
				if err := store.Save(hosts.Host{Name: "homelab", URL: "https://127.0.0.1:1", ControllerID: "c", Token: "t", Scopes: tc.scopes, PairedAt: time.Now()}); err != nil {
					t.Fatal(err)
				}
				rs := &rateStream{fakeStream: newFakeStream(), getErr: tc.getErr, theirs: []ratelimit.AccountLimits{{Account: "a"}}}
				var stored int
				mine := []ratelimit.AccountLimits{{Account: "mine"}}
				w := New(Options{
					Store: store, StateDir: dir, Spawn: newFakeSpawner().spawn,
					Dial:        func(hosts.Host) (Streamer, error) { return rs, nil },
					LocalLimits: func() []ratelimit.AccountLimits { return mine },
					StorePeer: func(host string, in []ratelimit.AccountLimits, _ time.Time) (int, error) {
						if host != "homelab" {
							t.Errorf("stored for %q", host)
						}
						stored++
						return len(in), nil
					},
				})
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() { w.Run(ctx); close(done) }()
				synctest.Wait()
				time.Sleep(DefaultRatelimitEvery + time.Second)
				synctest.Wait()
				cancel()
				<-done
				rs.mu.Lock()
				defer rs.mu.Unlock()
				wantGets := 2
				if tc.getErr != nil {
					wantGets = 1
				}
				if rs.gets != wantGets || stored != tc.wantStored {
					t.Errorf("gets=%d stored=%d", rs.gets, stored)
				}
				if len(rs.pushed) != tc.wantPushed {
					t.Errorf("pushes = %d, want %d", len(rs.pushed), tc.wantPushed)
				}
				for _, p := range rs.pushed {
					if len(p) != 1 || p[0].Account != "mine" {
						t.Errorf("pushed %+v, want this machine's own", p)
					}
				}
			})
		})
	}
}
