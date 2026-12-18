package fleetwatch

import (
	"sync"
	"testing"
	"time"
)

func TestMaybePruneRateLimited(t *testing.T) {
	var mu sync.Mutex
	var runs [][]string
	done := make(chan struct{}, 4)
	b := NewBus(&fakeSource{}, Options{
		PruneEvery: time.Hour,
		Prune: func(dirs []string) {
			mu.Lock()
			runs = append(runs, dirs)
			mu.Unlock()
			done <- struct{}{}
		},
	})
	b.cur = []Group{{Session: "a", RuntimeDir: "/a/.agentctl"}, {Session: "b", RuntimeDir: "/a/.agentctl"}, {Session: "c"}}

	b.maybePrune()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("prune did not run")
	}
	b.maybePrune() // within PruneEvery: skipped
	b.pruneMu.Lock()
	b.lastPrune = time.Now().Add(-2 * time.Hour)
	b.pruneMu.Unlock()
	// The first run may not have released its slot yet: retry until it does.
	deadline := time.Now().Add(5 * time.Second)
	for second := false; !second; {
		b.maybePrune()
		select {
		case <-done:
			second = true
		case <-time.After(5 * time.Millisecond):
			if time.Now().After(deadline) {
				t.Fatal("second prune did not run")
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(runs) != 2 || len(runs[0]) != 1 || runs[0][0] != "/a/.agentctl" {
		t.Errorf("runs = %v", runs)
	}
}
