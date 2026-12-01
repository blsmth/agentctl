package demo

import (
	"strings"
	"testing"
	"time"
)

func TestViewStep(t *testing.T) {
	scene := strings.Replace(storyScene, "  - screenshot\n", "  - view: billing\n  - view: orch\n  - screenshot\n", 1)
	s, err := ParseScene([]byte(scene))
	if err != nil {
		t.Fatal(err)
	}
	s.Name = "story"
	m := &Manifest{Label: "agentctl-demo-x", Root: "/r/agentctl-demo", Seeder: "/r/bin/agentctl-demo",
		Windows: map[string]WindowPlace{"orch": {Session: "agentctl-acme-api", ID: "@7"}}}
	tape, _, err := Tape(s, m, "/out/story", "/tmp/x.gif")
	if err != nil {
		t.Fatal(err)
	}
	want := "Hide\nCtrl+B\nType \":\"\nType `run-shell -b \"'/r/bin/agentctl-demo' view --root '/r/agentctl-demo' --label agentctl-demo-x --key billing\"`\nEnter\nSleep 1.5s\nShow\n"
	if !strings.Contains(tape, want) {
		t.Errorf("tape missing the view step:\n%s", tape)
	}

	m.Seeder = ""
	if _, _, err := Tape(s, m, "/out/story", "/tmp/x.gif"); err == nil || !strings.Contains(err.Error(), "no seeder") {
		t.Errorf("old manifest: err = %v", err)
	}

	bad := strings.Replace(storyScene, "  - screenshot\n", "  - view: ghost\n  - screenshot\n", 1)
	if _, err := ParseScene([]byte(bad)); err == nil || !strings.Contains(err.Error(), `view: no window or worker script with key "ghost"`) {
		t.Errorf("unknown view key: err = %v", err)
	}
	two := strings.Replace(storyScene, "  - screenshot\n", "  - view: orch\n    sleep: 1s\n  - screenshot\n", 1)
	if _, err := ParseScene([]byte(two)); err == nil || !strings.Contains(err.Error(), "exactly one action per step") {
		t.Errorf("view with sleep: err = %v", err)
	}
}

func TestViewTarget(t *testing.T) {
	l, err := NewLayout(t.TempDir() + "/agentctl-demo")
	if err != nil {
		t.Fatal(err)
	}
	m := &Manifest{Windows: map[string]WindowPlace{"orch": {Session: "s", ID: "@7"}}}
	if id, err := viewTarget(l, m, "orch", 0); err != nil || id != "@7" {
		t.Errorf("scene window = %q %v", id, err)
	}
	if _, err := viewTarget(l, m, "limiter", 50*time.Millisecond); err == nil || !strings.Contains(err.Error(), "has not started") {
		t.Errorf("worker not started: err = %v", err)
	}
	if err := writeStarted(l.Storyboard(), workerStarted{Key: "limiter", WindowID: "@12"}); err != nil {
		t.Fatal(err)
	}
	if id, err := viewTarget(l, m, "limiter", 0); err != nil || id != "@12" {
		t.Errorf("started worker = %q %v", id, err)
	}
}

func TestTmuxQuote(t *testing.T) {
	if got := tmuxQuote(`a "b" \c`); got != `"a \"b\" \\c"` {
		t.Errorf("tmuxQuote = %s", got)
	}
}

func TestPaneRunsGh(t *testing.T) {
	w := Window{Mode: "bare", State: "idle", Reply: Reply{Turns: []Turn{{Entries: []ReplyEntry{
		{Entry: Entry{Tool: "Bash", Input: map[string]any{"command": "gh pr merge 64 --squash"}}},
		{Entry: Entry{Tool: "Bash", Input: map[string]any{"command": "gh pr checks 64"}, Result: "scripted"}},
		{Entry: Entry{Tool: "Bash", Input: map[string]any{"command": "go test ./..."}, Result: "ok"}},
	}}}}}
	p, h, _, _ := testPane(t, w)
	h.runOut = "✓ Squashed and merged pull request acme/acme-api#64 (X)\n"
	typeString(p, "merge\r")
	var runs []string
	for _, c := range h.calls {
		if strings.HasPrefix(c, "run: ") {
			runs = append(runs, c)
		}
	}
	if want := []string{"run: gh pr merge 64 --squash", "run: gh pr checks 64"}; strings.Join(runs, "|") != strings.Join(want, "|") {
		t.Errorf("runs = %q, want %q (go test is not run)", runs, want)
	}
	es := p.turn.entries
	if es[1].Result != "✓ Squashed and merged pull request acme/acme-api#64 (X)" {
		t.Errorf("gh result = %q, want its output", es[1].Result)
	}
	if es[2].Result != "scripted" {
		t.Errorf("gh with result = %q, want the scripted result", es[2].Result)
	}
}

func TestIsGh(t *testing.T) {
	for cmd, want := range map[string]bool{"gh pr view 3": true, "gh": true, "ghost run": false, "echo gh": false, "": false} {
		if got := isGh(cmd); got != want {
			t.Errorf("isGh(%q) = %v", cmd, got)
		}
	}
}
