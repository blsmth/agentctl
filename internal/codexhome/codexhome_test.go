package codexhome

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/blsmth/agentctl/internal/testenv"
)

func TestMain(m *testing.M) {
	testenv.Main(m)
}

// TestHashMatchesCodex pins Hash to trusted_hash values Codex 0.178 wrote
// into config.toml when its hooks were trusted in the TUI (captured with
// /tmp/codex-capture/hook.sh as the command).
func TestHashMatchesCodex(t *testing.T) {
	tests := []struct {
		name string
		hook Hook
		want string
	}{
		{"pre_tool_use 0:0", Hook{Event: "PreToolUse", Command: "/tmp/codex-capture/hook.sh PreToolUse", Timeout: 30},
			"sha256:465ac72d95af239174909ee7ac2615d738a8e773017322de027acc105d5520ce"},
		{"pre_tool_use 0:1", Hook{Event: "PreToolUse", Command: "/tmp/codex-capture/hook-deny.sh", Timeout: 30},
			"sha256:bfcdd170de7bc37100d338d4f0fceea09d2c23e48b907cf8536a2717db15b033"},
		{"session_start", Hook{Event: "SessionStart", Command: "/tmp/codex-capture/hook.sh SessionStart", Timeout: 30},
			"sha256:8ca6232b2323370e79e08354f5ea7c2445db4585b63ca5aa15b54fcd922a8e63"},
		{"user_prompt_submit", Hook{Event: "UserPromptSubmit", Command: "/tmp/codex-capture/hook.sh UserPromptSubmit", Timeout: 30},
			"sha256:5238b868a3a04dc84857b7bd06a6f025ee87fadea6740b406ee725bb687df3fe"},
		{"permission_request", Hook{Event: "PermissionRequest", Command: "/tmp/codex-capture/hook.sh PermissionRequest", Timeout: 30},
			"sha256:6aae7e8f107ef530521fdbeaec8cdce9bba165d8a2fc795fb0b9dc426e97f82f"},
		{"stop", Hook{Event: "Stop", Command: "/tmp/codex-capture/hook.sh Stop", Timeout: 30},
			"sha256:60268880f3df4ea911b42456310c8eeb622fb3e5ae341a986ad0b85401b9cf22"},
		{"interrupt (3s)", Hook{Event: "Interrupt", Command: "/tmp/codex-capture/hook.sh Interrupt", Timeout: 3},
			"sha256:7948056c536fce9f2b014ff73b00831a662755d4d97268c374be734022a3a55e"},
		{"session_end (3s)", Hook{Event: "SessionEnd", Command: "/tmp/codex-capture/hook.sh SessionEnd", Timeout: 3},
			"sha256:ef09117eb7a617158fe6f43b527f639249bbdff32fcee5495a79877d9bd9874a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Hash(tt.hook); got != tt.want {
				t.Errorf("Hash = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestSnakeEvent(t *testing.T) {
	for in, want := range map[string]string{
		"PreToolUse": "pre_tool_use", "SessionStart": "session_start", "Stop": "stop",
		"UserPromptSubmit": "user_prompt_submit", "PermissionRequest": "permission_request",
	} {
		if got := SnakeEvent(in); got != want {
			t.Errorf("SnakeEvent(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTOMLString(t *testing.T) {
	tests := []struct{ in, want string }{
		{`plain`, `"plain"`},
		{`say "hi"`, `"say \"hi\""`},
		{"a\nb", `"a\nb"`},
		{`C:\path`, `"C:\\path"`},
		{"tab\there", `"tab\there"`},
		{"bell\x07", `"bell\u0007"`},
		{"123", `"123"`},
		{"[x]", `"[x]"`},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got := TOMLString(tt.in)
			if got != tt.want {
				t.Fatalf("TOMLString = %s, want %s", got, tt.want)
			}
			doc, err := decodeTOML([]byte("v = " + got))
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if doc["v"] != tt.in {
				t.Errorf("round trip = %q, want %q", doc["v"], tt.in)
			}
		})
	}
}

func testHooks() []Hook { return AgentctlHooks("agentctl") }

const userHooksJSON = `{
  "note": "user key",
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "~/bin/my-hook", "timeout": 5}]}
    ],
    "PreCompact": [
      {"hooks": [{"type": "command", "command": "echo compact"}]}
    ]
  }
}
`

const userConfig = `# my codex config
model = "gpt-6.3-astra" # inline comment

[tui]
screen_reader_detection_done = true

# trusted by hand
[projects."/Users/me/src/repo"]
trust_level = "trusted"
`

func writeHome(t *testing.T, hooksJSON, config string) string {
	t.Helper()
	dir := t.TempDir()
	if hooksJSON != "" {
		if err := os.WriteFile(filepath.Join(dir, HooksFile), []byte(hooksJSON), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if config != "" {
		if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInstallPreservesUserContentAndIsIdempotent(t *testing.T) {
	dir := writeHome(t, userHooksJSON, userConfig)
	res, err := Install(dir, testHooks())
	if err != nil {
		t.Fatal(err)
	}
	if !res.HooksChanged || !res.TrustChanged {
		t.Fatalf("first install changed nothing: %+v", res)
	}
	cfg := read(t, res.ConfigPath)
	if !strings.HasPrefix(cfg, userConfig) {
		t.Errorf("config.toml was not appended to; user content changed:\n%s", cfg)
	}

	var hj struct {
		Note  string                       `json:"note"`
		Hooks map[string][]json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(read(t, res.HooksPath)), &hj); err != nil {
		t.Fatal(err)
	}
	if hj.Note != "user key" {
		t.Errorf("top-level user key lost")
	}
	if len(hj.Hooks["PreCompact"]) != 1 {
		t.Errorf("user PreCompact hook lost")
	}
	pre := hj.Hooks["PreToolUse"]
	if len(pre) != 3 || !strings.Contains(string(pre[0]), "my-hook") {
		t.Fatalf("PreToolUse groups = %s, want the user's first then agentctl's two", pre)
	}

	problems, err := Check(dir, testHooks())
	if err != nil || len(problems) != 0 {
		t.Fatalf("Check after install = %v, %v", problems, err)
	}

	hooksBefore, cfgBefore := read(t, res.HooksPath), cfg
	res2, err := Install(dir, testHooks())
	if err != nil {
		t.Fatal(err)
	}
	if res2.HooksChanged || res2.TrustChanged {
		t.Errorf("second install changed files: %+v", res2)
	}
	if read(t, res.HooksPath) != hooksBefore || read(t, res.ConfigPath) != cfgBefore {
		t.Error("second install rewrote a file")
	}
	if n := strings.Count(cfgBefore, "[hooks.state."); n != len(testHooks()) {
		t.Errorf("config has %d trust tables, want %d", n, len(testHooks()))
	}
}

func TestInstallTrustKeysUseCodexLayout(t *testing.T) {
	dir := writeHome(t, "", "")
	res, err := Install(dir, testHooks())
	if err != nil {
		t.Fatal(err)
	}
	cfg := read(t, res.ConfigPath)
	real, _ := filepath.EvalSymlinks(res.HooksPath)
	for _, want := range []string{
		`[hooks.state."` + real + `:pre_tool_use:0:0"]`,
		`[hooks.state."` + real + `:pre_tool_use:1:0"]`,
		`[hooks.state."` + real + `:session_end:0:0"]`,
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config.toml lacks %s:\n%s", want, cfg)
		}
	}
}

func TestInstallReplacesChangedPrefix(t *testing.T) {
	dir := writeHome(t, userHooksJSON, userConfig)
	if _, err := Install(dir, AgentctlHooks("/old/agentctl")); err != nil {
		t.Fatal(err)
	}
	res, err := Install(dir, testHooks())
	if err != nil {
		t.Fatal(err)
	}
	if !res.HooksChanged || !res.TrustChanged {
		t.Fatalf("prefix change not written: %+v", res)
	}
	hj := read(t, res.HooksPath)
	if strings.Contains(hj, "/old/agentctl") {
		t.Errorf("old hook commands left behind:\n%s", hj)
	}
	cfg := read(t, res.ConfigPath)
	if n := strings.Count(cfg, "[hooks.state."); n != len(testHooks()) {
		t.Errorf("config has %d trust tables after a prefix change, want %d (updated in place):\n%s", n, len(testHooks()), cfg)
	}
	if problems, err := Check(dir, testHooks()); err != nil || len(problems) != 0 {
		t.Fatalf("Check = %v, %v", problems, err)
	}
}

func TestCheckReportsDrift(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, res Result)
		want   string
	}{
		{"no hooks", func(t *testing.T, res Result) { os.Remove(res.HooksPath) }, "missing or changed"},
		{"stale hash", func(t *testing.T, res Result) {
			cfg := read(t, res.ConfigPath)
			i := strings.Index(cfg, `trusted_hash = "sha256:`) + len(`trusted_hash = "sha256:`)
			os.WriteFile(res.ConfigPath, []byte(cfg[:i]+"00"+cfg[i+2:]), 0o600) //nolint:errcheck
		}, "stale"},
		{"no trust", func(t *testing.T, res Result) { os.WriteFile(res.ConfigPath, nil, 0o600) }, "not trusted"}, //nolint:errcheck
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeHome(t, "", "")
			res, err := Install(dir, testHooks())
			if err != nil {
				t.Fatal(err)
			}
			tt.mutate(t, res)
			problems, err := Check(dir, testHooks())
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(strings.Join(problems, "\n"), tt.want) {
				t.Errorf("problems = %q, want one containing %q", problems, tt.want)
			}
		})
	}
}

func TestInstallRefusesBrokenFiles(t *testing.T) {
	tests := []struct {
		name, hooks, config string
	}{
		{"malformed hooks.json", "{not json", ""},
		{"malformed config.toml", "", "this is = = not toml"},
		{"inline hooks table", "", "hooks = { state = {} }\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeHome(t, tt.hooks, tt.config)
			if _, err := Install(dir, testHooks()); err == nil {
				t.Fatal("Install succeeded on a broken file")
			}
			if tt.config != "" && read(t, filepath.Join(dir, ConfigFile)) != tt.config {
				t.Error("broken config.toml was rewritten")
			}
		})
	}
}

func TestInstallConcurrent(t *testing.T) {
	dir := writeHome(t, userHooksJSON, userConfig)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			if _, err := Install(dir, testHooks()); err != nil {
				errs <- err
			}
			if _, err := TrustProject(dir, t.TempDir()); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	cfg := read(t, filepath.Join(dir, ConfigFile))
	if n := strings.Count(cfg, "[hooks.state."); n != len(testHooks()) {
		t.Errorf("%d trust tables after concurrent installs, want %d", n, len(testHooks()))
	}
	if n := strings.Count(cfg, "[projects."); n != 9 {
		t.Errorf("%d project tables, want 9 (1 user + 8 trusted)", n)
	}
	if _, err := decodeTOML([]byte(cfg)); err != nil {
		t.Errorf("config.toml no longer parses: %v", err)
	}
}

func TestTrustProject(t *testing.T) {
	proj := t.TempDir()
	real, _ := filepath.EvalSymlinks(proj)

	t.Run("appends once", func(t *testing.T) {
		dir := writeHome(t, "", userConfig)
		for range 2 {
			ok, err := TrustProject(dir, proj)
			if err != nil || !ok {
				t.Fatalf("TrustProject = %v, %v", ok, err)
			}
		}
		cfg := read(t, filepath.Join(dir, ConfigFile))
		if !strings.HasPrefix(cfg, userConfig) {
			t.Errorf("user content changed:\n%s", cfg)
		}
		if n := strings.Count(cfg, `[projects."`+real+`"]`); n != 1 {
			t.Errorf("%d tables for the project, want 1:\n%s", n, cfg)
		}
	})
	t.Run("keeps an explicit untrusted", func(t *testing.T) {
		in := userConfig + "\n[projects.\"" + real + "\"]\ntrust_level = \"untrusted\"\n"
		dir := writeHome(t, "", in)
		ok, err := TrustProject(dir, proj)
		if err != nil || ok {
			t.Fatalf("TrustProject = %v, %v; want false, nil", ok, err)
		}
		if read(t, filepath.Join(dir, ConfigFile)) != in {
			t.Error("config changed")
		}
	})
	t.Run("adds trust_level to an existing table", func(t *testing.T) {
		in := "[projects.\"" + real + "\"] # mine\nother = 1\n\n[tui]\nx = 1\n"
		dir := writeHome(t, "", in)
		ok, err := TrustProject(dir, proj)
		if err != nil || !ok {
			t.Fatalf("TrustProject = %v, %v", ok, err)
		}
		got := read(t, filepath.Join(dir, ConfigFile))
		want := "[projects.\"" + real + "\"] # mine\ntrust_level = \"trusted\"\nother = 1\n\n[tui]\nx = 1\n"
		if got != want {
			t.Errorf("config =\n%s\nwant\n%s", got, want)
		}
	})
	t.Run("symlinked config keeps its link", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(t.TempDir(), "dotfiles-config.toml")
		os.WriteFile(target, []byte(userConfig), 0o644) //nolint:errcheck
		if err := os.Symlink(target, filepath.Join(dir, ConfigFile)); err != nil {
			t.Fatal(err)
		}
		if _, err := TrustProject(dir, proj); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Lstat(filepath.Join(dir, ConfigFile)); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("config.toml is no longer a symlink")
		}
		if !strings.Contains(read(t, target), real) {
			t.Error("link target not updated")
		}
		if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o644 {
			t.Errorf("mode = %v, want 0644 kept", fi.Mode().Perm())
		}
	})
}

func TestIsAgentctlCommand(t *testing.T) {
	for cmd, want := range map[string]bool{
		"agentctl hook-pre-tool --harness codex":           true,
		"'/opt/x/agentctl' hook-stop --harness codex  ":    true,
		"agentctl hook-pre-tool":                           false,
		"~/bin/my-hook --harness codex":                    false,
		"/tmp/codex-capture/hook.sh PreToolUse":            false,
		"agentctl hook-pre-tool --harness codex && rm -rf": false,
	} {
		if got := IsAgentctlCommand(cmd); got != want {
			t.Errorf("IsAgentctlCommand(%q) = %v, want %v", cmd, got, want)
		}
	}
}

// TestDisabledHookRepairedAndReported: Codex skips a hook whose state has
// enabled = false however its hash reads. Check reports it and Install
// turns it back on.
func TestDisabledHookRepairedAndReported(t *testing.T) {
	dir := writeHome(t, "", "")
	res, err := Install(dir, testHooks())
	if err != nil {
		t.Fatal(err)
	}
	cfg := read(t, res.ConfigPath)
	real, _ := filepath.EvalSymlinks(res.HooksPath)
	header := `[hooks.state."` + real + `:pre_tool_use:1:0"]` + "\n"
	i := strings.Index(cfg, header)
	if i < 0 {
		t.Fatalf("no validate-bash trust table:\n%s", cfg)
	}
	cfg = cfg[:i+len(header)] + "enabled = false\n" + cfg[i+len(header):]
	if err := os.WriteFile(res.ConfigPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	problems, err := Check(dir, testHooks())
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(problems, "\n"); !strings.Contains(got, `"hook-validate-bash" is disabled`) {
		t.Fatalf("problems = %q, want the disabled validate-bash hook", problems)
	}

	res2, err := Install(dir, testHooks())
	if err != nil {
		t.Fatal(err)
	}
	if !res2.TrustChanged {
		t.Error("Install did not rewrite config.toml")
	}
	after := read(t, res.ConfigPath)
	if !strings.Contains(after, header+"enabled = true\n") || strings.Contains(after, "enabled = false") {
		t.Errorf("hook not re-enabled in place:\n%s", after)
	}
	if problems, err := Check(dir, testHooks()); err != nil || len(problems) != 0 {
		t.Errorf("Check after repair = %v, %v", problems, err)
	}
}

// TestAgentctlHooksRegisterTitle: hook-title runs on UserPromptSubmit and
// Stop, after each event's own hook (so the groups an older install wrote
// keep their indices and trust keys), and not on Codex's lazy SessionStart.
func TestAgentctlHooksRegisterTitle(t *testing.T) {
	byEvent := map[string][]string{}
	for _, h := range testHooks() {
		byEvent[h.Event] = append(byEvent[h.Event], hookName(h.Command))
		if hookName(h.Command) == "hook-title" {
			if !strings.HasSuffix(h.Command, " "+HarnessArg) || !IsAgentctlCommand(h.Command) {
				t.Errorf("hook-title command %q lacks %q", h.Command, HarnessArg)
			}
			if h.Timeout != TitleTimeout || h.Matcher != "" {
				t.Errorf("hook-title on %s = %+v", h.Event, h)
			}
		}
	}
	for ev, want := range map[string][]string{
		"UserPromptSubmit": {"hook-user-prompt", "hook-title"},
		"Stop":             {"hook-check-done", "hook-title"},
		"SessionStart":     {"hook-session-start"},
	} {
		if got := byEvent[ev]; strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s hooks = %v, want %v", ev, got, want)
		}
	}
}

// withoutTitle is the hook set agentctl installed before hook-title.
func withoutTitle(hooks []Hook) []Hook {
	var out []Hook
	for _, h := range hooks {
		if hookName(h.Command) != "hook-title" {
			out = append(out, h)
		}
	}
	return out
}

// TestInstallAddsTitleToOlderInstall: an install from before hook-title is
// reported as missing it, and the next install adds it with trust entries at
// group 1 while every earlier group keeps its trust key and hash.
func TestInstallAddsTitleToOlderInstall(t *testing.T) {
	dir := writeHome(t, "", "")
	old, err := Install(dir, withoutTitle(testHooks()))
	if err != nil {
		t.Fatal(err)
	}
	oldCfg := read(t, old.ConfigPath)

	problems, err := Check(dir, testHooks())
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 2 {
		t.Fatalf("Check on an older install = %q, want hook-title missing on UserPromptSubmit and Stop", problems)
	}
	for _, p := range problems {
		if !strings.Contains(p, `"hook-title" missing or changed`) {
			t.Errorf("problem %q", p)
		}
	}

	res, err := Install(dir, testHooks())
	if err != nil {
		t.Fatal(err)
	}
	if !res.HooksChanged || !res.TrustChanged {
		t.Fatalf("hook-title not written: %+v", res)
	}
	cfg := read(t, res.ConfigPath)
	if !strings.HasPrefix(cfg, oldCfg) {
		t.Errorf("existing trust entries changed:\n--- before\n%s\n--- after\n%s", oldCfg, cfg)
	}
	trusted, err := trustedHashes([]byte(cfg))
	if err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(res.HooksPath)
	for _, h := range testHooks() {
		if hookName(h.Command) != "hook-title" {
			continue
		}
		key := TrustKey(real, h, 1)
		if got := trusted[key]; got != Hash(h) {
			t.Errorf("trust for %s = %q, want %q", key, got, Hash(h))
		}
	}
	if problems, err := Check(dir, testHooks()); err != nil || len(problems) != 0 {
		t.Fatalf("Check after reinstall = %v, %v", problems, err)
	}
}
