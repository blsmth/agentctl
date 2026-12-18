package serve

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// makeClone creates a clone at dir whose origin is github.com/<slug>.
func makeClone(t *testing.T, dir, slug string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = git@github.com:" + slug + ".git\n"
	if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// realDir resolves t.TempDir's symlinks (macOS /var -> /private/var), as
// the finder reports resolved paths.
func realDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestRepoFinder(t *testing.T) {
	root := realDir(t)
	outside := realDir(t)
	clone := makeClone(t, filepath.Join(root, "blsmth", "agentctl"), "blsmth/agentctl")
	// A second clone of the same repo, shallower: the scan prefers it, but
	// a known project dir wins over the scan.
	short := makeClone(t, filepath.Join(root, "agentctl"), "blsmth/agentctl")
	makeClone(t, filepath.Join(root, "a", "b", "c", "deep"), "blsmth/deep")
	three := makeClone(t, filepath.Join(root, "x", "y", "z"), "blsmth/three")
	makeClone(t, filepath.Join(root, ".hidden", "h"), "blsmth/hidden")
	makeClone(t, filepath.Join(outside, "o"), "blsmth/outside")
	linked := makeClone(t, filepath.Join(outside, "linked"), "blsmth/linked")
	if err := os.Symlink(linked, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	// A worktree (.git file) is never a target, even when known.
	wt := filepath.Join(root, "wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(clone, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeClone(t, filepath.Join(root, "proj", "node_modules", "dep"), "blsmth/dep")

	known := []string{filepath.Join(outside, "o"), wt}
	clock := newClock()
	f := newRepoFinder([]string{root, filepath.Join(root, "missing")}, func() []string { return known }, clock.Now)

	tests := []struct {
		slug string
		want string
	}{
		{"blsmth/agentctl", short},
		{"BLSMTH/AgentCtl", short},
		{"blsmth/three", three},
		{"blsmth/deep", ""},    // depth 4
		{"blsmth/hidden", ""},  // hidden dir
		{"blsmth/outside", ""}, // known but outside the roots
		{"blsmth/linked", ""},  // symlinked dir, not followed
		{"blsmth/dep", ""},     // node_modules
		{"blsmth/none", ""},
	}
	for _, tt := range tests {
		got, ok := f.find(tt.slug)
		if got != tt.want || ok != (tt.want != "") {
			t.Errorf("find(%s) = %q %v, want %q", tt.slug, got, ok, tt.want)
		}
	}

	known = append(known, clone)
	if got, _ := f.find("blsmth/agentctl"); got != clone {
		t.Errorf("known project not preferred: %q", got)
	}
}

func TestRepoFinderNoRoots(t *testing.T) {
	root := realDir(t)
	clone := makeClone(t, filepath.Join(root, "x"), "o/x")
	f := newRepoFinder([]string{"relative/dir", filepath.Join(root, "missing")}, func() []string { return []string{clone} }, time.Now)
	if got, ok := f.find("o/x"); ok {
		t.Errorf("found %q with no usable root", got)
	}
}

// TestRepoFinderCache: a scan is reused for repoScanTTL; a miss rescans only
// once repoRescanAfter has passed, so "clone it there and retry" works.
func TestRepoFinderCache(t *testing.T) {
	root := realDir(t)
	clock := newClock()
	f := newRepoFinder([]string{root}, func() []string { return nil }, clock.Now)
	calls := 0
	real := f.slugOf
	f.slugOf = func(dir string) string { calls++; return real(dir) }

	if _, ok := f.find("o/new"); ok {
		t.Fatal("found before clone")
	}
	makeClone(t, filepath.Join(root, "new"), "o/new")
	if _, ok := f.find("o/new"); ok {
		t.Error("rescanned on a miss right after a scan")
	}
	clock.Advance(repoRescanAfter + time.Second)
	got, ok := f.find("o/new")
	if !ok || got != filepath.Join(root, "new") {
		t.Fatalf("after clone and wait: %q %v", got, ok)
	}
	before := calls
	clock.Advance(time.Minute)
	if _, ok := f.find("o/new"); !ok || calls != before+1 {
		t.Errorf("cached hit: ok %v, slug reads %d (want one re-check)", ok, calls-before)
	}
	// A removed clone is not returned from the cache.
	if err := os.RemoveAll(filepath.Join(root, "new")); err != nil {
		t.Fatal(err)
	}
	if got, ok := f.find("o/new"); ok {
		t.Errorf("removed clone returned: %q", got)
	}
}
