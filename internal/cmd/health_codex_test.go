package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/codexhome"
)

func TestPrintCodexHooksHealth(t *testing.T) {
	hooks := codexhome.AgentctlHooks("agentctl")
	t.Run("never used prints nothing", func(t *testing.T) {
		var b bytes.Buffer
		printCodexHooksHealth(&b, t.TempDir(), hooks)
		if b.Len() != 0 {
			t.Errorf("output = %q", b.String())
		}
	})
	t.Run("healthy", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := codexhome.Install(dir, hooks); err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		printCodexHooksHealth(&b, dir, hooks)
		if !strings.Contains(b.String(), "hooks installed and trusted") {
			t.Errorf("output = %q", b.String())
		}
	})
	t.Run("older install without hook-title", func(t *testing.T) {
		dir := t.TempDir()
		var old []codexhome.Hook
		for _, h := range hooks {
			if !strings.Contains(h.Command, " hook-title ") {
				old = append(old, h)
			}
		}
		if len(old) == len(hooks) {
			t.Fatal("no hook-title in the Codex hook set")
		}
		if _, err := codexhome.Install(dir, old); err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		printCodexHooksHealth(&b, dir, hooks)
		if out := b.String(); !strings.Contains(out, "HOOKS NEED REPAIR") || !strings.Contains(out, `"hook-title" missing`) {
			t.Errorf("output = %q", out)
		}
	})
	t.Run("untrusted", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := codexhome.Install(dir, hooks); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, codexhome.ConfigFile), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		printCodexHooksHealth(&b, dir, hooks)
		if out := b.String(); !strings.Contains(out, "HOOKS NEED REPAIR") || !strings.Contains(out, "not trusted") {
			t.Errorf("output = %q", out)
		}
	})
}
