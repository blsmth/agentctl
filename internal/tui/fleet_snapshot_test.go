package tui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFleetLoadSnapshot(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", root)
	t.Setenv("PROJECT", root)
	t.Setenv("AGENTCTL_REGISTRY_DIR", filepath.Join(root, "registry"))
	script := `#!/bin/sh
case "$1" in
 list-panes) printf 'agentctl-p\t%s/p\t@1\t/p\tshell\n' "$PROJECT"
 printf 'agentctl-q\t%s/q\t@1\t/p\tshell\n' "$PROJECT" ;;
 *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(root, "tmux"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	msg := fleetLoadCmd()().(fleetLoadedMsg)
	if msg.err != nil || len(msg.groups) != 2 {
		t.Fatalf("groups %d, err %v", len(msg.groups), msg.err)
	}
	for _, g := range msg.groups {
		if len(g.Rows) != 1 || !g.Rows[0].Shell || len(g.SnapshotMeta()) != 0 {
			t.Errorf("unexpected shell group %+v", g)
		}
	}
}
