package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDispatchApprovalFor(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	repo := filepath.Join(home, "code", "repo")
	other := filepath.Join(home, "code", "other")
	for _, d := range []string{repo, other} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		cfg     Config
		root    string
		want    string
		project string // raw project-layer dispatch_approval
	}{
		{"unlisted uses global", Config{DispatchApproval: "all", DispatchApprovalProjects: map[string]string{repo: "off"}}, other, DispatchApprovalAll, ""},
		{"listed absolute key", Config{DispatchApproval: "all", DispatchApprovalProjects: map[string]string{repo: "off"}}, repo, DispatchApprovalOff, ""},
		{"tilde key", Config{DispatchApprovalProjects: map[string]string{"~/code/repo": "off"}}, repo, DispatchApprovalOff, ""},
		{"trailing slash and dots", Config{DispatchApprovalProjects: map[string]string{"~/code/./repo/": "off"}}, repo, DispatchApprovalOff, ""},
		{"symlinked key", Config{DispatchApprovalProjects: map[string]string{link: "off"}}, repo, DispatchApprovalOff, ""},
		{"symlinked root", Config{DispatchApprovalProjects: map[string]string{repo: "off"}}, link, DispatchApprovalOff, ""},
		{"entry tighter than global", Config{DispatchApproval: "off", DispatchApprovalProjects: map[string]string{repo: "all"}}, repo, DispatchApprovalAll, ""},
		{"unknown value fails closed", Config{DispatchApproval: "off", DispatchApprovalProjects: map[string]string{repo: "bogus"}}, repo, DispatchApprovalAll, ""},
		{"empty value fails closed", Config{DispatchApproval: "off", DispatchApprovalProjects: map[string]string{repo: ""}}, repo, DispatchApprovalAll, ""},
		{"relative key ignored", Config{DispatchApproval: "all", DispatchApprovalProjects: map[string]string{"code/repo": "off"}}, repo, DispatchApprovalAll, ""},
		{"duplicate keys take strictest", Config{DispatchApprovalProjects: map[string]string{repo: "off", "~/code/repo": "all"}}, repo, DispatchApprovalAll, ""},
		{"empty root is unlisted", Config{DispatchApproval: "all", DispatchApprovalProjects: map[string]string{repo: "off"}}, "", DispatchApprovalAll, ""},
		{"project file tightens entry", Config{DispatchApprovalProjects: map[string]string{repo: "off"}}, repo, DispatchApprovalNonReview, "non-review"},
		{"project file cannot loosen entry", Config{DispatchApprovalProjects: map[string]string{repo: "all"}}, repo, DispatchApprovalAll, "off"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.cfg.projectDispatchApproval = tt.project
			if got := tt.cfg.DispatchApprovalFor(tt.root); got != tt.want {
				t.Errorf("DispatchApprovalFor(%q) = %q, want %q", tt.root, got, tt.want)
			}
		})
	}
}

func TestDispatchApprovalForCaseInsensitiveOnMac(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Repo")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{DispatchApproval: "all", DispatchApprovalProjects: map[string]string{strings.ToLower(root): "off"}}
	want := DispatchApprovalAll
	if runtime.GOOS == "darwin" {
		want = DispatchApprovalOff
	}
	if got := cfg.DispatchApprovalFor(root); got != want {
		t.Errorf("DispatchApprovalFor(%q) = %q, want %q", root, got, want)
	}
}

func TestStricterDispatchApproval(t *testing.T) {
	tests := []struct{ a, b, want string }{
		{"off", "all", "all"},
		{"all", "off", "all"},
		{"off", "", "non-review"},
		{"off", "off", "off"},
		{"bogus", "off", "all"},
	}
	for _, tt := range tests {
		if got := StricterDispatchApproval(tt.a, tt.b); got != tt.want {
			t.Errorf("StricterDispatchApproval(%q, %q) = %q, want %q", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestDispatchApprovalWarningProjects(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		want []string
	}{
		{"fine", Config{DispatchApprovalProjects: map[string]string{"/a": "off", "~/b": "all"}}, nil},
		{"unknown value", Config{DispatchApprovalProjects: map[string]string{"/a": "nope"}}, []string{`dispatch_approval_projects["/a"] "nope"`, `treating it as "all"`}},
		{"empty value", Config{DispatchApprovalProjects: map[string]string{"/a": ""}}, []string{`dispatch_approval_projects["/a"] ""`}},
		{"relative key", Config{DispatchApprovalProjects: map[string]string{"a/b": "off"}}, []string{`key "a/b" is not an absolute`}},
		{"both global and project", Config{DispatchApproval: "x", DispatchApprovalProjects: map[string]string{"/a": "y"}}, []string{`dispatch_approval "x"`, `; dispatch_approval_projects["/a"] "y"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.cfg.DispatchApprovalWarning()
			if len(tt.want) == 0 && got != "" {
				t.Fatalf("DispatchApprovalWarning() = %q, want none", got)
			}
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("DispatchApprovalWarning() = %q, want it to contain %q", got, w)
				}
			}
		})
	}
}

func TestProjectDispatchApprovalProjectsDropped(t *testing.T) {
	lines := captureIgnoredLines(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeLayers(t, `{"dispatch_approval":"all"}`, `{"dispatch_approval_projects":{"/x":"off"}}`)
	cfg := Load()
	if len(cfg.DispatchApprovalProjects) != 0 {
		t.Errorf("DispatchApprovalProjects = %v, want the project map dropped", cfg.DispatchApprovalProjects)
	}
	if got := cfg.DispatchApprovalFor("/x"); got != DispatchApprovalAll {
		t.Errorf("DispatchApprovalFor(/x) = %q, want all", got)
	}
	if !strings.Contains(strings.Join(*lines, "\n"), `"dispatch_approval_projects"`) {
		t.Errorf("no warning about dispatch_approval_projects in %q", *lines)
	}
}

func TestLoadDispatchApprovalProjectsWithProjectLayer(t *testing.T) {
	captureIgnoredLines(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	tests := []struct {
		name, global, project, want string
	}{
		{"entry applies", `{"dispatch_approval":"all","dispatch_approval_projects":{"/x":"off"}}`, `{}`, DispatchApprovalOff},
		// The project file's "non-review" is dropped from the merged global
		// mode (looser than all) but still tightens the "off" entry.
		{"project file tightens entry", `{"dispatch_approval":"all","dispatch_approval_projects":{"/x":"off"}}`, `{"dispatch_approval":"non-review"}`, DispatchApprovalNonReview},
		{"project file off keeps entry", `{"dispatch_approval_projects":{"/x":"all"}}`, `{"dispatch_approval":"off"}`, DispatchApprovalAll},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writeLayers(t, tt.global, tt.project)
			if got := Load().DispatchApprovalFor("/x"); got != tt.want {
				t.Errorf("DispatchApprovalFor(/x) = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDispatchApprovalSettingsLooserThan(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	strict := filepath.Join(home, "strict")
	if err := os.MkdirAll(strict, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(strict, link); err != nil {
		t.Fatal(err)
	}
	parse := func(s string) DispatchApprovalSettings {
		t.Helper()
		got, err := ParseDispatchApprovalSettings([]byte(s))
		if err != nil {
			t.Fatalf("parse %q: %v", s, err)
		}
		return got
	}
	tests := []struct {
		name, before, after string
		want                bool
	}{
		{"unrelated edit", `{"dispatch_approval":"all"}`, `{"dispatch_approval":"all","theme":"x"}`, false},
		{"global loosened", `{"dispatch_approval":"all"}`, `{"dispatch_approval":"off"}`, true},
		{"global tightened", `{"dispatch_approval":"off"}`, `{"dispatch_approval":"all"}`, false},
		{"entry added looser than global", `{}`, `{"dispatch_approval_projects":{"/a":"off"}}`, true},
		{"entry added equal to global", `{"dispatch_approval":"all"}`, `{"dispatch_approval":"all","dispatch_approval_projects":{"/a":"all"}}`, false},
		{"entry added stricter than global", `{}`, `{"dispatch_approval_projects":{"/a":"all"}}`, false},
		{"entry added with unknown value", `{}`, `{"dispatch_approval_projects":{"/a":"bogus"}}`, false},
		{"entry added with empty value", `{"dispatch_approval":"all"}`, `{"dispatch_approval":"all","dispatch_approval_projects":{"/a":""}}`, false},
		{"entry loosened", `{"dispatch_approval_projects":{"/a":"all"}}`, `{"dispatch_approval_projects":{"/a":"non-review"}}`, true},
		{"entry tightened", `{"dispatch_approval_projects":{"/a":"off"}}`, `{"dispatch_approval_projects":{"/a":"all"}}`, false},
		{"stricter entry removed", `{"dispatch_approval_projects":{"/a":"all"}}`, `{}`, true},
		{"looser entry removed", `{"dispatch_approval":"all","dispatch_approval_projects":{"/a":"off"}}`, `{"dispatch_approval":"all"}`, false},
		{"map removed with stricter entry", `{"dispatch_approval":"off","dispatch_approval_projects":{"/a":"all","/b":"off"}}`, `{"dispatch_approval":"off"}`, true},
		{"key respelled same project", `{"dispatch_approval_projects":{"~/a":"all"}}`, `{"dispatch_approval_projects":{"` + filepath.Join(home, "a") + `":"all"}}`, false},
		{"duplicate looser key added", `{"dispatch_approval_projects":{"~/a":"all"}}`, `{"dispatch_approval_projects":{"~/a":"all","` + filepath.Join(home, "a") + `":"off"}}`, false},
		// The symlink resolves to the same project today, but deleting it
		// later would drop the strict entry: the literal key counts too.
		{"strict key renamed to a symlink to it", `{"dispatch_approval":"off","dispatch_approval_projects":{"` + strict + `":"all"}}`, `{"dispatch_approval":"off","dispatch_approval_projects":{"` + link + `":"all"}}`, true},
		{"symlink key added beside the strict key", `{"dispatch_approval":"off","dispatch_approval_projects":{"` + strict + `":"all"}}`, `{"dispatch_approval":"off","dispatch_approval_projects":{"` + strict + `":"all","` + link + `":"all"}}`, false},
		{"off key renamed to a symlink of a strict project", `{"dispatch_approval":"all","dispatch_approval_projects":{"/elsewhere":"off"}}`, `{"dispatch_approval":"all","dispatch_approval_projects":{"` + link + `":"off"}}`, true},
		{"global loosened but entry kept", `{"dispatch_approval":"all","dispatch_approval_projects":{"/a":"all"}}`, `{"dispatch_approval":"non-review","dispatch_approval_projects":{"/a":"all"}}`, true},
		{"global tightened entry looser stays", `{"dispatch_approval":"non-review","dispatch_approval_projects":{"/a":"off"}}`, `{"dispatch_approval":"all","dispatch_approval_projects":{"/a":"off"}}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parse(tt.after).LooserThan(parse(tt.before)); got != tt.want {
				t.Errorf("LooserThan = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseDispatchApprovalSettings(t *testing.T) {
	got, err := ParseDispatchApprovalSettings([]byte(`{"dispatch_approval":"all","dispatch_approval_projects":{"/a":"off"}}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	if string(b) != `{"dispatch_approval":"all","dispatch_approval_projects":{"/a":"off"}}` {
		t.Errorf("settings = %s", b)
	}
	if _, err := ParseDispatchApprovalSettings([]byte(`{"dispatch_approval_projects":[]}`)); err == nil {
		t.Error("want an error for a non-object map")
	}
	if got, err := ParseDispatchApprovalSettings([]byte("  ")); err != nil || got.Mode != "" || got.Projects != nil {
		t.Errorf("empty = %+v, %v", got, err)
	}
}
