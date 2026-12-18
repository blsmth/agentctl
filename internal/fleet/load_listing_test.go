package fleet

import (
	"errors"
	"testing"

	"github.com/blsmth/agentctl/internal/registry"
	"github.com/blsmth/agentctl/internal/tmux"
)

// TestLoadListsTmuxOnce: a load reads tmux with one call however many sessions
// there are, and a window linked into two sessions shows under both.
func TestLoadListsTmuxOnce(t *testing.T) {
	registry.SetDirForTest(t.TempDir())
	t.Cleanup(func() { registry.SetDirForTest("") })
	prevAll, prevWins := listAllFn, listWindowsFn
	t.Cleanup(func() { listAllFn, listWindowsFn = prevAll, prevWins })

	calls := 0
	listAllFn = func() (tmux.Listing, error) {
		calls++
		return tmux.Listing{
			Sessions: []tmux.SessionInfo{{Name: "agentctl-a", Path: t.TempDir()}, {Name: "agentctl-b", Path: t.TempDir()}},
			Windows: map[string][]tmux.WindowInfo{
				"agentctl-a": {{ID: "@1", Name: "one"}, {ID: "@2", Name: "linked"}},
				"agentctl-b": {{ID: "@2", Name: "linked"}, {ID: "@3", Name: "three"}},
			},
		}, nil
	}
	listWindowsFn = func(string) ([]tmux.WindowInfo, error) {
		t.Error("per-session tmux listing used by load")
		return nil, errors.New("unexpected")
	}

	groups, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Errorf("tmux listings = %d, want 1", calls)
	}
	ids := map[string][]string{}
	for _, g := range groups {
		for _, r := range g.Rows {
			ids[g.Session] = append(ids[g.Session], r.WindowID)
		}
	}
	if len(groups) != 2 || len(ids["agentctl-a"]) != 2 || ids["agentctl-a"][1] != "@2" || len(ids["agentctl-b"]) != 2 || ids["agentctl-b"][0] != "@2" {
		t.Errorf("rows by session = %v", ids)
	}
}

// TestLoadFailedAndEmptyListing: a failed listing yields no rows for the
// remote-only registry entries (empty metadata), an empty server no rows.
func TestLoadFailedAndEmptyListing(t *testing.T) {
	registry.SetDirForTest(t.TempDir())
	t.Cleanup(func() { registry.SetDirForTest("") })
	if err := registry.Register(registry.Entry{SessionName: "agentctl-r", RuntimeDir: t.TempDir(), Host: "remote"}); err != nil {
		t.Fatal(err)
	}
	prev := listAllFn
	t.Cleanup(func() { listAllFn = prev })

	listAllFn = func() (tmux.Listing, error) { return tmux.Listing{}, errors.New("tmux failed") }
	groups, err := Load()
	if err != nil || len(groups) != 1 || len(groups[0].Rows) != 0 {
		t.Fatalf("failed listing: %v, %+v", err, groups)
	}
	if m := groups[0].SnapshotMeta(); m == nil || len(m) != 0 {
		t.Errorf("meta = %#v, want empty", m)
	}

	listAllFn = func() (tmux.Listing, error) { return tmux.Listing{}, nil }
	groups, err = Load()
	for _, g := range groups {
		if g.Live() && len(g.Rows) != 0 {
			t.Fatalf("empty server: %v, %+v", err, groups)
		}
	}
	if err != nil {
		t.Fatalf("empty server: %v", err)
	}
}
