package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// secretFixture is a state dir with serve/hosts/homelab.json, a symlink to
// the hosts dir and a project dir elsewhere.
type secretFixture struct {
	home, state, serve, hostsDir, record, link, project string
}

func newSecretFixture(t *testing.T) secretFixture {
	t.Helper()
	home := t.TempDir()
	// Resolve the temp dir itself (macOS /var -> /private/var) so the
	// expected paths are what the guard computes.
	if r, err := filepath.EvalSymlinks(home); err == nil {
		home = r
	}
	t.Setenv("HOME", home)
	f := secretFixture{home: home}
	f.state = filepath.Join(home, ".local", "state", "agentctl")
	f.serve = filepath.Join(f.state, "serve")
	f.hostsDir = filepath.Join(f.serve, "hosts")
	f.record = filepath.Join(f.hostsDir, "homelab.json")
	f.link = filepath.Join(home, "innocent")
	f.project = filepath.Join(home, "code", "proj")
	for _, d := range []string{f.hostsDir, f.project} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(f.record, []byte(`{"token":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.hostsDir, f.link); err != nil {
		t.Fatal(err)
	}
	orig := serveStateDir
	t.Cleanup(func() { serveStateDir = orig })
	serveStateDir = func() string { return f.serve }
	return f
}

func TestSecretReadTarget(t *testing.T) {
	f := newSecretFixture(t)
	in := func(kv ...string) json.RawMessage {
		m := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		b, _ := json.Marshal(m)
		return b
	}
	tests := []struct {
		name     string
		tool     string
		input    json.RawMessage
		cwd      string
		wantDeny bool
	}{
		// Read
		{"read record", "Read", in("file_path", f.record), f.project, true},
		{"read record tilde", "Read", in("file_path", "~/.local/state/agentctl/serve/hosts/homelab.json"), f.project, true},
		{"read record relative", "Read", in("file_path", "../../.local/state/agentctl/serve/hosts/homelab.json"), f.project, true},
		{"read record dotdot", "Read", in("file_path", filepath.Join(f.project, "..", "..", ".local/state/agentctl/serve/hosts/homelab.json")), f.project, true},
		{"read via symlinked dir", "Read", in("file_path", filepath.Join(f.link, "homelab.json")), f.project, true},
		{"read hosts dir", "Read", in("file_path", f.hostsDir), f.project, true},
		{"read missing record", "Read", in("file_path", filepath.Join(f.hostsDir, "other.json")), f.project, true},
		{"read project file", "Read", in("file_path", filepath.Join(f.project, "main.go")), f.project, false},
		{"read sibling serve file", "Read", in("file_path", filepath.Join(f.serve, "serve.log")), f.project, false},
		{"read hostsx sibling", "Read", in("file_path", f.hostsDir+"x/a.json"), f.project, false},
		// A Read of an ancestor opens only that path.
		{"read state dir", "Read", in("file_path", f.state), f.project, false},
		{"read without path", "Read", in(), f.project, false},
		// Grep
		{"grep hosts dir", "Grep", in("pattern", "token", "path", f.hostsDir), f.project, true},
		{"grep record", "Grep", in("pattern", "token", "path", f.record), f.project, true},
		{"grep serve dir", "Grep", in("pattern", "token", "path", f.serve), f.project, true},
		{"grep state dir", "Grep", in("pattern", "token", "path", f.state), f.project, true},
		{"grep home", "Grep", in("pattern", "token", "path", "~"), f.project, true},
		{"grep cwd inside hosts", "Grep", in("pattern", "token"), f.hostsDir, true},
		{"grep cwd is home", "Grep", in("pattern", "token"), f.home, true},
		{"grep via symlink", "Grep", in("pattern", "token", "path", f.link), f.project, true},
		{"grep project", "Grep", in("pattern", "token", "path", f.project), f.project, false},
		{"grep cwd project", "Grep", in("pattern", "token"), f.project, false},
		{"grep pattern mentions hosts dir", "Grep", in("pattern", f.hostsDir, "path", f.project), f.project, false},
		// Glob
		{"glob hosts dir", "Glob", in("pattern", "*.json", "path", f.hostsDir), f.project, true},
		{"glob absolute pattern", "Glob", in("pattern", f.hostsDir+"/*.json"), f.project, true},
		{"glob tilde pattern", "Glob", in("pattern", "~/.local/state/agentctl/serve/hosts/*"), f.project, true},
		{"glob recursive from state", "Glob", in("pattern", "**/*.json", "path", f.state), f.project, true},
		{"glob relative pattern up", "Glob", in("pattern", "../../.local/state/**/*.json"), f.project, true},
		{"glob partial dir name", "Glob", in("pattern", "ho*/*.json", "path", f.serve), f.project, true},
		// ".." segments: after the first wildcard the root can't bound the pattern.
		{"glob dotdot after wildcard", "Glob", in("pattern", "/tmp/*/../.local/state/agentctl/serve/hosts/*"), f.project, true},
		{"glob dotdot after wildcard tilde", "Glob", in("pattern", "~/*/../.local/state/agentctl/serve/hosts/*"), f.project, true},
		{"glob dotdot after wildcard path", "Glob", in("pattern", "*/../../../.local/state/agentctl/serve/hosts/*", "path", f.project), f.project, true},
		{"glob dotdot after dir wildcard", "Glob", in("pattern", "/tmp/a*/../b"), f.project, true},
		{"glob dotdot after recursive", "Glob", in("pattern", "**/../x"), f.project, true},
		{"glob dotdot before wildcard", "Glob", in("pattern", f.home+"/x/../.local/state/agentctl/serve/hosts/*"), f.project, true},
		{"glob dotdot before wildcard relative", "Glob", in("pattern", "../../.local/state/agentctl/serve/hosts/*.json"), f.project, true},
		{"glob dotdot before wildcard stays in project", "Glob", in("pattern", "sub/../*.go", "path", f.project), f.project, false},
		{"glob dotdot name not segment", "Glob", in("pattern", "*/a..b/*.go", "path", f.project), f.project, false},
		{"glob brace dotdot empty alt", "Glob", in("pattern", f.home+"/code/{..,}/.local/state/agentctl/serve/hosts/*"), f.project, true},
		{"glob brace dotdot only", "Glob", in("pattern", "/tmp/*/{..}/.local/state/agentctl/serve/hosts/*"), f.project, true},
		{"glob brace dotdot second", "Glob", in("pattern", "/tmp/*/{x,..}/.local/state/agentctl/serve/hosts/*"), f.project, true},
		{"glob brace dotdot first", "Glob", in("pattern", "/tmp/*/{..,x}/y"), f.project, true},
		{"grep glob brace dotdot", "Grep", in("pattern", "token", "path", f.project, "glob", "{..,}/.local/**"), f.project, true},
		{"grep glob brace dotdot second", "Grep", in("pattern", "token", "path", f.project, "glob", "{x,..}/.local/**"), f.project, true},
		{"glob brace plain", "Glob", in("pattern", "{a,b}/*.go", "path", f.project), f.project, false},
		{"grep glob brace plain", "Grep", in("pattern", "token", "path", f.project, "glob", "*.{go,md}"), f.project, false},
		{"grep glob dotdot","Grep", in("pattern", "token", "path", f.project, "glob", "*/../../.local/**"), f.project, true},
		{"grep glob plain", "Grep", in("pattern", "token", "path", f.project, "glob", "*.go"), f.project, false},
		{"glob project", "Glob", in("pattern", "**/*.go"), f.project, false},
		{"glob project path", "Glob", in("pattern", "**/*.go", "path", f.project), f.project, false},
		// Other tools are not this guard's business.
		{"write record", "Write", in("file_path", f.record), f.project, false},
		{"bash", "Bash", in("command", "cat "+f.record), f.project, false},
		{"bad input", "Read", json.RawMessage(`nope`), f.project, false},
	}
	if runtime.GOOS == "darwin" {
		// APFS is case-insensitive by default: another spelling of the dir
		// is the same dir.
		upper := strings.Replace(f.record, "/serve/hosts/", "/SERVE/Hosts/", 1)
		if _, err := os.Stat(upper); err == nil {
			tests = append(tests, struct {
				name     string
				tool     string
				input    json.RawMessage
				cwd      string
				wantDeny bool
			}{"read case variant", "Read", in("file_path", upper), f.project, true})
		}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := secretReadTarget(tt.tool, tt.input, tt.cwd)
			if (got != "") != tt.wantDeny {
				t.Errorf("secretReadTarget(%s, %s, cwd %s) = %q, wantDeny %v", tt.tool, tt.input, tt.cwd, got, tt.wantDeny)
			}
		})
	}
}

// TestSecretReadTargetNoStateDir: without a resolvable state dir the guard
// has nothing to protect and allows the call.
func TestSecretReadTargetNoStateDir(t *testing.T) {
	orig := serveStateDir
	t.Cleanup(func() { serveStateDir = orig })
	serveStateDir = func() string { return "" }
	if got := secretReadTarget("Read", json.RawMessage(`{"file_path":"/x/serve/hosts/a.json"}`), "/"); got != "" {
		t.Errorf("no state dir: got %q", got)
	}
}

func TestPreTool_DeniesHostCredentialRead(t *testing.T) {
	f := newSecretFixture(t)
	input, _ := json.Marshal(map[string]any{
		"tool_name":  "Read",
		"tool_input": map[string]string{"file_path": f.record},
		"cwd":        f.project,
	})
	var exits []int
	origExit := exitFunc
	t.Cleanup(func() { exitFunc = origExit })
	out, stderr := runHookCaptured(t, map[string]string{"AGENTCTL": "1", "AGENTCTL_WINDOW_ID": "", "TMUX_PANE": ""}, string(input), func() {
		exitFunc = func(code int) { exits = append(exits, code) }
		PreTool()
	})
	decision, reason := decisionOf(t, out)
	if decision != "deny" || !strings.Contains(reason, "controller credentials") {
		t.Errorf("decision %q reason %q, want a credential deny", decision, reason)
	}
	if len(exits) != 1 || exits[0] != 2 {
		t.Errorf("exit codes = %v, want [2]", exits)
	}
	if !strings.Contains(stderr, "agentctl host list") {
		t.Errorf("stderr %q should point at agentctl host list", stderr)
	}
}
