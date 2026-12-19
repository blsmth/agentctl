package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/launchopts"
)

func harnessMenuAgents() []MenuAgent {
	return []MenuAgent{
		{Name: "plain", Section: SectionUser, Dir: "/work", Model: "opus"},
		{Name: "cx", Section: SectionUser, Dir: "/work", Harness: "codex", Model: "sonnet"},
		{Name: "cxm", Section: SectionUser, Dir: "/work", Harness: "codex", Model: "gpt-5"},
		{Name: "pie", Section: SectionUser, Dir: "/work", Harness: "pi"},
		{Name: "bad", Section: SectionUser, Dir: "/work", Harness: "nonesuch"},
	}
}

func harnessMenu(t *testing.T, agent string, mut func(*MenuConfig)) MenuModel {
	t.Helper()
	m := newTestMenu(t, func(c *MenuConfig) {
		c.Agents = harnessMenuAgents()
		if mut != nil {
			mut(c)
		}
	})
	return moveTo(t, m, agent)
}

func TestHarnessFormDefaults(t *testing.T) {
	tests := []struct {
		agent, harness, model string
	}{
		{"plain", "claude", "opus"},
		{"cx", "codex", launchopts.Inherit}, // Claude alias is not a Codex model
		{"cxm", "codex", "gpt-5"},
		{"pie", "pi", launchopts.Inherit},
		{"bad", "claude", launchopts.Inherit}, // unknown name: the launch reports it
	}
	for _, tt := range tests {
		t.Run(tt.agent, func(t *testing.T) {
			m := harnessMenu(t, tt.agent, nil)
			if m.opts.harness != tt.harness || m.opts.model != tt.model {
				t.Errorf("harness=%q model=%q, want %q/%q", m.opts.harness, m.opts.model, tt.harness, tt.model)
			}
		})
	}
	if got := harnessChoices(); strings.Join(got, ",") != "claude,codex,pi" {
		t.Errorf("choices = %v", got)
	}
}

func TestHarnessLaunchResult(t *testing.T) {
	tests := []struct {
		name  string
		agent string
		keys  []string
		want  MenuResult
	}{
		{"untouched claude", "plain", []string{"enter"}, MenuResult{Action: "launch", Agent: "plain", Dir: "/work"}},
		{"untouched codex agent sends nothing", "cx", []string{"enter"}, MenuResult{Action: "launch", Agent: "cx", Dir: "/work"}},
		{"claude to codex", "plain", []string{"tab", "up", "right", "enter"},
			MenuResult{Action: "launch", Agent: "plain", Dir: "/work", Harness: "codex"}},
		{"claude to pi", "plain", []string{"tab", "up", "right", "right", "enter"},
			MenuResult{Action: "launch", Agent: "plain", Dir: "/work", Harness: "pi"}},
		{"codex agent back to claude is explicit", "cx", []string{"tab", "up", "left", "enter"},
			MenuResult{Action: "launch", Agent: "cx", Dir: "/work", Harness: "claude"}},
		{"there and back is untouched", "plain", []string{"tab", "up", "right", "left", "enter"},
			MenuResult{Action: "launch", Agent: "plain", Dir: "/work"}},
		{"codex free-text model", "plain", []string{"tab", "up", "right", "down", "down", "space", "g", "p", "t", "-", "5", "enter", "enter"},
			MenuResult{Action: "launch", Agent: "plain", Dir: "/work", Harness: "codex", Model: "gpt-5"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := press(t, harnessMenu(t, tc.agent, nil), tc.keys...)
			if got := m.Result(); got != tc.want {
				t.Errorf("result = %+v\nwant     %+v", got, tc.want)
			}
		})
	}
}

func TestHarnessCodexDisablesBackendAndDropsClaudeModel(t *testing.T) {
	m := harnessMenu(t, "u2", func(c *MenuConfig) { c.Agents = menuTestAgents() }) // backend nous
	if m.opts.backend != "nous" {
		t.Fatalf("setup: backend %q", m.opts.backend)
	}
	m, _ = press(t, m, "tab", "up", "right") // harness -> codex
	if m.opts.harness != "codex" {
		t.Fatalf("harness = %q", m.opts.harness)
	}
	if m.opts.model != launchopts.Inherit {
		t.Errorf("model = %q, want inherit (nous slug at its default moves to codex default)", m.opts.model)
	}
	if view := ansi.Strip(strings.Join(m.sheetLines(90, 20), "\n")); !strings.Contains(view, "n/a on codex") {
		t.Errorf("backend row should read n/a on codex:\n%s", view)
	}
	// Backend cannot be cycled on codex and is never sent.
	m, _ = press(t, m, "down", "right")
	if m.opts.backend != "nous" {
		t.Errorf("backend changed on codex: %q", m.opts.backend)
	}
	m, _ = press(t, m, "enter")
	if r := m.Result(); r.Backend != "" || r.Harness != "codex" || r.Model != "" {
		t.Errorf("result = %+v", r)
	}
}

func TestHarnessSwitchModelRules(t *testing.T) {
	t.Run("claude alias reset on codex", func(t *testing.T) {
		m := harnessMenu(t, "plain", nil)
		m.opts.model = "sonnet" // chosen by the user, not the default
		m, _ = press(t, m, "tab", "up", "right")
		if m.opts.model != launchopts.Inherit {
			t.Errorf("model = %q, want inherit", m.opts.model)
		}
	})
	t.Run("edited model kept when still valid", func(t *testing.T) {
		m := harnessMenu(t, "pie", nil)
		m.opts.model = "my-model"
		m, _ = press(t, m, "tab", "up", "right") // pi -> claude (wraps? claude,codex,pi: pi+1 wraps to claude)
		if m.opts.harness != "claude" || m.opts.model != "my-model" {
			t.Errorf("harness=%q model=%q", m.opts.harness, m.opts.model)
		}
		m, _ = press(t, m, "right") // -> codex
		if m.opts.model != "my-model" {
			t.Errorf("model on codex = %q, want kept", m.opts.model)
		}
	})
	t.Run("default follows the harness back", func(t *testing.T) {
		m := harnessMenu(t, "plain", nil)
		m, _ = press(t, m, "tab", "up", "right", "left")
		if m.opts.model != "opus" {
			t.Errorf("model = %q, want the agent's opus again", m.opts.model)
		}
	})
	t.Run("ctrl+u resets harness", func(t *testing.T) {
		m, _ := press(t, harnessMenu(t, "plain", nil), "tab", "up", "right", "ctrl+u")
		if m.opts.harness != "claude" {
			t.Errorf("harness = %q", m.opts.harness)
		}
	})
}

func TestHarnessValidation(t *testing.T) {
	t.Run("claude model on codex rejected on the model field", func(t *testing.T) {
		m := harnessMenu(t, "plain", nil)
		m, _ = press(t, m, "tab", "up", "right")
		m.opts.model = "claude-opus-4-1"
		m, _ = press(t, m, "enter")
		if m.view != viewSheet || m.field != fModel || !strings.Contains(m.errMsg, "Codex cannot run") {
			t.Errorf("view=%v field=%v err=%q", m.view, m.field, m.errMsg)
		}
	})
	t.Run("missing program of the agent's own harness rejected on the harness row", func(t *testing.T) {
		m := harnessMenu(t, "cx", func(c *MenuConfig) {
			c.Preflight = func(n string) error {
				if n == "codex" {
					return errors.New("the codex binary is not on PATH (install it)")
				}
				return nil
			}
		})
		if m.opts.harness != "codex" {
			t.Fatalf("own harness must stay selected, got %q", m.opts.harness)
		}
		m, _ = press(t, m, "enter")
		if m.view != viewSheet || m.field != fHarness || m.errMsg != "codex not installed" {
			t.Errorf("view=%v field=%v err=%q", m.view, m.field, m.errMsg)
		}
		if m.Result().Action == "launch" {
			t.Error("must not launch")
		}
		row := ansi.Strip(strings.Join(m.sheetLines(90, 20), "\n"))
		if !strings.Contains(row, "codex not installed") {
			t.Errorf("hint missing:\n%s", row)
		}
	})
	t.Run("arrows skip a missing harness", func(t *testing.T) {
		m := harnessMenu(t, "plain", func(c *MenuConfig) {
			c.Preflight = func(n string) error {
				if n == "codex" {
					return errors.New("missing")
				}
				return nil
			}
		})
		m, _ = press(t, m, "tab", "up", "right")
		if m.opts.harness != "pi" {
			t.Errorf("harness = %q, want pi", m.opts.harness)
		}
		m, _ = press(t, m, "left")
		if m.opts.harness != "claude" {
			t.Errorf("harness = %q, want claude", m.opts.harness)
		}
	})
}

func TestHarnessRowRendered(t *testing.T) {
	m := harnessMenu(t, "plain", nil)
	m, _ = press(t, m, "tab")
	view := ansi.Strip(strings.Join(m.sheetLines(90, 20), "\n"))
	if !strings.Contains(view, "Harness") || !strings.Contains(view, "claude") || !strings.Contains(view, "codex") {
		t.Errorf("sheet lacks the harness row:\n%s", view)
	}
}
