package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/registry"
	"github.com/blsmth/agentctl/internal/serve/fleetwatch"
)

func snapshotFixture(t *testing.T) (registry.Entry, func(string)) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("PATH", root)
	t.Setenv("AGENTCTL_REGISTRY_DIR", filepath.Join(root, "registry"))
	t.Setenv("PROJECT", root)
	script := `#!/bin/sh
case "$1" in
 list-panes) [ -z "$FAIL_LIST" ] || exit 1
 if [ "$2" != "-a" ]; then printf '@1\t/p\tworker\n'; exit 0; fi
 printf 'agentctl-p\t%s\t@1\t/p\tworker\n' "$PROJECT"
 if [ -n "$SECOND" ]; then printf 'agentctl-q\t%s\t@1\t/p\tworker\n' "$SECOND"; fi ;;
 *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(root, "tmux"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	e := registry.Entry{SessionName: "agentctl-p", ProjectDir: "/p", RuntimeDir: filepath.Join(root, ".agentctl")}
	dir := filepath.Join(e.RuntimeDir, "windows")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return e, func(id string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "@1.json"), []byte(`{"session_id":"`+id+`"}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// Both local sessions and the remote deliberately reuse the same window ID.
func TestFleetSnapshotPaths(t *testing.T) {
	e, write := snapshotFixture(t)
	write("aaaa")
	q := t.TempDir()
	t.Setenv("SECOND", q)
	dir := filepath.Join(q, ".agentctl", "windows")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "@1.json"), []byte(`{"session_id":"bbbb"}`), 0600); err != nil {
		t.Fatal(err)
	}
	remote := remoteGroup("nas", nil, remoteWin("@1", "worker", "idle", "cccc", "remote"))
	remote.RuntimeDir = e.RuntimeDir
	stubRemote(t, []fleet.Group{remote}, nil)
	want := map[string]string{"agentctl-p": "aaaa", "agentctl-q": "bbbb"}
	t.Run("status", func(t *testing.T) {
		rows, _, err := collectStatusRows(StatusOptions{})
		if err != nil || len(rows) != 3 {
			t.Fatalf("status rows %d, err %v", len(rows), err)
		}
		for _, r := range rows {
			if r.meta.SessionID != want[r.group.Session] {
				t.Errorf("%s metadata %q", r.group.Session, r.meta.SessionID)
			}
		}
	})
	t.Run("serve", func(t *testing.T) {
		groups, err := (fleetwatch.LiveSource{}).Fleet()
		if err != nil || len(groups) != 2 {
			t.Fatalf("serve groups %d, err %v", len(groups), err)
		}
		for _, g := range groups {
			if g.Meta["@1"].SessionID != want[g.Session] {
				t.Errorf("%s metadata %q", g.Session, g.Meta["@1"].SessionID)
			}
		}
	})
}

func TestFleetSnapshotJSON(t *testing.T) {
	e, write := snapshotFixture(t)
	write("aaaa")
	local := fleet.LoadGroup(e)
	remote := remoteGroup("nas", &fleet.HostState{Since: remoteNow, Error: "offline"}, remoteWin("@1", "remote", "idle", "bbbb", "remote"))
	remote.RuntimeDir = e.RuntimeDir
	groups := []fleet.Group{local, remote}
	var status []statusJSONRow
	for _, r := range statusRowsFromGroups(groups, StatusOptions{}) {
		j := r.jsonRow()
		if j.RuntimeDir != "" {
			j.RuntimeDir = "<runtime>" // a temp dir
		}
		status = append(status, j)
	}
	served := fleetwatch.FromFleet(groups)
	if len(served[1].Meta) != 0 {
		t.Fatal("remote group read local metadata")
	}
	for name, v := range map[string]any{"snapshot_status.golden": status, "snapshot_group.golden": served[0]} {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		checkGolden(t, name, append(b, '\n'))
	}
}

func TestFleetSnapshotConsumers(t *testing.T) {
	for _, first := range []string{"aaaa", ""} {
		t.Run("initial_"+first, func(t *testing.T) {
			e, write := snapshotFixture(t)
			if first != "" {
				write(first)
			}
			a := fleet.LoadGroup(e)
			write("bbbb")
			for _, tc := range []struct {
				g    fleet.Group
				want string
			}{{a, first}, {fleet.LoadGroup(e), "bbbb"}} {
				groups := []fleet.Group{tc.g}
				rows := statusRowsFromGroups(groups, StatusOptions{})
				served := fleetwatch.FromFleet(groups)[0]
				if len(rows) != 1 || len(served.Rows) != 1 {
					t.Fatalf("missing rows for %q", tc.want)
				}
				for _, got := range []string{rows[0].row.SessionID, rows[0].meta.SessionID, served.Rows[0].SessionID, served.Meta["@1"].SessionID} {
					if got != tc.want {
						t.Errorf("got session %q, want %q", got, tc.want)
					}
				}
			}
		})
	}
}

func TestLookupWindowFailedListing(t *testing.T) {
	_, write := snapshotFixture(t)
	write("aaaa")
	if got := lookupWindowBySession("aaaa"); got != "@1" {
		t.Fatalf("lookup = %q", got)
	}
	t.Setenv("FAIL_LIST", "1")
	if got := lookupWindowBySession("aaaa"); got != "" {
		t.Fatalf("failed listing returned %q", got)
	}
}
