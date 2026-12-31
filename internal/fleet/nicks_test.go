package fleet

import (
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/blsmth/agentctl/internal/registry"
	"github.com/blsmth/agentctl/internal/tmux"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// TestLiveNicks: the nicks of windows tmux lists across every local session
// (stored, or derived from a legacy session name); a record whose window is
// gone frees its nick; remote registry entries never count.
func TestLiveNicks(t *testing.T) {
	registry.SetDirForTest(t.TempDir())
	t.Cleanup(func() { registry.SetDirForTest("") })
	prevAll, prevRecs := listAllFn, allFromFn
	t.Cleanup(func() { listAllFn, allFromFn = prevAll, prevRecs })

	pathA, pathB := t.TempDir(), t.TempDir()
	remoteDir := t.TempDir()
	if err := registry.Register(registry.Entry{SessionName: "agentctl-r", RuntimeDir: remoteDir, Host: "homelab"}); err != nil {
		t.Fatal(err)
	}
	recs := map[string]map[string]windowstate.WindowState{
		windowstate.WindowsDirFor(filepath.Join(pathA, ".agentctl")): {
			"@1": {Nick: "proud-raven", SessionName: "agent-x-issue-1-proud-raven"},
			"@2": {SessionName: "brandon-a-1-calm-cedar"},      // legacy: derived
			"@3": {SessionName: "agent-x-issue-3"},             // no nick at all
			"@9": {Nick: "gone-window", SessionName: "closed"}, // tmux no longer lists @9
		},
		windowstate.WindowsDirFor(filepath.Join(pathB, ".agentctl")): {
			"@4": {Nick: "warm-wren"},
		},
		windowstate.WindowsDirFor(remoteDir): {
			"@5": {Nick: "tidy-tulip"},
		},
	}
	allFromFn = func(dir string) map[string]windowstate.WindowState { return recs[dir] }
	listAllFn = func() (tmux.Listing, error) {
		return tmux.Listing{
			Sessions: []tmux.SessionInfo{{Name: "agentctl-a", Path: pathA}, {Name: "agentctl-b", Path: pathB}},
			Windows: map[string][]tmux.WindowInfo{
				"agentctl-a": {{ID: "@1"}, {ID: "@2"}, {ID: "@3"}},
				"agentctl-b": {{ID: "@4"}},
				"agentctl-r": {{ID: "@5"}},
			},
		}, nil
	}
	got := slices.Sorted(maps.Keys(LiveNicks()))
	want := []string{"calm-cedar", "proud-raven", "warm-wren"}
	if !slices.Equal(got, want) {
		t.Errorf("LiveNicks = %v, want %v", got, want)
	}

	listAllFn = func() (tmux.Listing, error) { return tmux.Listing{}, errors.New("tmux failed") }
	if n := LiveNicks(); len(n) != 0 {
		t.Errorf("LiveNicks with tmux failing = %v, want empty", n)
	}
}

// TestMetaNick: Meta and the row carry the stored nick, else the one a
// legacy session name ends in; a name with no valid pair has none.
func TestMetaNick(t *testing.T) {
	recs := map[string]windowstate.WindowState{
		"@1": {Nick: "proud-raven", SessionName: "my-rename"},
		"@2": {SessionName: "brandon-agentctl-265-calm-cedar"},
		"@3": {SessionName: "agent-code-reviewer-review-pr-573-5641d6c3"},
	}
	m := metaFromRecords(recs)
	for id, want := range map[string]string{"@1": "proud-raven", "@2": "calm-cedar", "@3": ""} {
		if got := m[id].Nick; got != want {
			t.Errorf("Meta[%s].Nick = %q, want %q", id, got, want)
		}
		if got := RowFromRecord(id, recs[id]).Nick; got != want {
			t.Errorf("row %s Nick = %q, want %q", id, got, want)
		}
	}
}
