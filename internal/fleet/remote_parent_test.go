package fleet

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/windowstate"
)

// TestRemoteParentSurfaces checks a window a controller dispatched to this
// host carries windowstate's remote_parent into its fleet Window (and so
// /v1/fleet), and that other windows omit it.
func TestRemoteParentSurfaces(t *testing.T) {
	dir := t.TempDir()
	winDir := windowstate.WindowsDirFor(dir)
	if err := os.MkdirAll(winDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"@4.json": `{"state":"working","mode":"dispatch","remote_parent":{"controller_id":"c0ffee","controller_name":"macbook","window":"@12","session_id":"s-1","agent":"orch"}}`,
		"@5.json": `{"state":"working","mode":"dispatch"}`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(winDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	meta := LoadMeta(Group{RuntimeDir: dir})
	want := RemoteParent{ControllerID: "c0ffee", Window: "@12", SessionID: "s-1", Agent: "orch"}
	if got := meta["@4"].RemoteParent; got != want {
		t.Errorf("meta remote parent = %+v, want %+v", got, want)
	}
	row := Row{}
	row.Name, row.WindowID, row.State = "go-engineer", "@4", "working"
	w := ToWindow(row, meta["@4"])
	b, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	if w.RemoteParent != want || !strings.Contains(string(b), `"remote_parent":{"controller_id":"c0ffee","window":"@12","session_id":"s-1","agent":"orch"}`) {
		t.Errorf("window = %s", b)
	}
	row.WindowID = "@5"
	if b, _ := json.Marshal(ToWindow(row, meta["@5"])); strings.Contains(string(b), "remote_parent") {
		t.Errorf("local window has remote_parent: %s", b)
	}
}
