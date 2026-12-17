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
 list-sessions) echo "agentctl-p|$PROJECT/p"
 echo "agentctl-q|$PROJECT/q" ;;
 list-panes) printf '@1\t/p\tshell\n' ;;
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
