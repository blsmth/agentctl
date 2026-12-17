package fleet

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/blsmth/agentctl/internal/registry"
	"github.com/blsmth/agentctl/internal/tmux"
	"github.com/blsmth/agentctl/internal/windowstate"
)

func TestSessionReads(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		shells, fail, standalone bool
		rows, scans              int
	}{
		{name: "agents", rows: 1, scans: 1},
		{name: "with shells", shells: true, rows: 2, scans: 1},
		{name: "failed listing", fail: true},
		{name: "standalone", standalone: true, rows: 1, scans: 1},
		{name: "standalone failure", standalone: true, fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			list, scan := listWindowsFn, allFromFn
			t.Cleanup(func() { listWindowsFn, allFromFn = list, scan })
			lists, scans := 0, 0
			failure := errors.New("listing failed")
			listWindowsFn = func(string) ([]tmux.WindowInfo, error) {
				lists++
				if tc.fail {
					return nil, failure
				}
				return []tmux.WindowInfo{{ID: "@1", Name: "worker"}, {ID: "@2", Name: "shell"}}, nil
			}
			allFromFn = func(dir string) map[string]windowstate.WindowState {
				scans++
				return scan(dir)
			}
			e := registry.Entry{SessionName: "project", RuntimeDir: t.TempDir()}
			if tc.standalone {
				agents, err := LoadAgents(e.SessionName, e.RuntimeDir)
				if len(agents) != tc.rows || (tc.fail && (!errors.Is(err, failure) || agents != nil)) || (!tc.fail && err != nil) {
					t.Fatalf("agents %v, error %v", agents, err)
				}
			} else {
				g := loadGroup(e, tc.shells)
				if len(g.Rows) != tc.rows || g.Rollup != RollupIdle || (tc.shells && !g.Rows[1].Shell) {
					t.Fatalf("unexpected group %+v", g)
				}
				if m := g.SnapshotMeta(); m == nil || len(m) != 0 {
					t.Fatalf("expected empty metadata, got %#v", m)
				}
			}
			if lists != 1 || scans != tc.scans {
				t.Fatalf("lists/scans %d/%d, want 1/%d", lists, scans, tc.scans)
			}
		})
	}
}

func TestGroupSnapshotLifetime(t *testing.T) {
	list := listWindowsFn
	t.Cleanup(func() { listWindowsFn = list })
	listWindowsFn = func(string) ([]tmux.WindowInfo, error) {
		return []tmux.WindowInfo{{ID: "@1", Name: "worker"}}, nil
	}
	e := registry.Entry{SessionName: "project", RuntimeDir: t.TempDir()}
	dir := filepath.Join(e.RuntimeDir, "windows")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("@1.json", "{")
	empty := LoadGroup(e)
	write("@1.json", `{"state":"blocked","pending_tool":"Edit","spawned_by":"@9"}`)
	write("@9.json", `{"task":"orphan"}`)
	a := LoadGroup(e)
	want := LoadMeta(a)
	write("@1.json", `{"state":"working","pending_tool":"Read"}`)
	if err := os.Remove(filepath.Join(dir, "@9.json")); err != nil {
		t.Fatal(err)
	}
	b := LoadGroup(e)
	if m := empty.SnapshotMeta(); m == nil || len(m) != 0 || empty.Rows[0].State != "idle" {
		t.Fatalf("empty snapshot changed: %+v", empty)
	}
	if m := a.SnapshotMeta(); !maps.Equal(m, want) || m["@9"].Task != "orphan" || m["@1"].SpawnedBy != "@9" || m["@1"].Parent() != "" || len(a.Rows) != 1 || a.Rows[0].State != "blocked" || a.Rows[0].PendingTool != "Edit" {
		t.Fatalf("first snapshot: %+v", a)
	}
	if m := b.SnapshotMeta(); len(m) != 1 || m["@1"].PendingTool != "Read" || b.Rows[0].State != "working" || b.Rows[0].PendingTool != "" {
		t.Fatalf("next snapshot: %+v", b)
	}
	manual := Group{RuntimeDir: e.RuntimeDir}
	if !maps.Equal(manual.SnapshotMeta(), b.SnapshotMeta()) || !maps.Equal(LoadMeta(a), b.SnapshotMeta()) {
		t.Fatal("fresh reads missed updated record")
	}
	remote := a
	remote.Host = "remote"
	if m := remote.SnapshotMeta(); m == nil || len(m) != 0 {
		t.Fatal("remote exposed local metadata")
	}
}
