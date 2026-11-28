package main

import (
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/hooks"
)

// TestDispatchValueFlagsKnownToHooks checks every value-taking dispatch flag
// is one the dispatch gates skip the value of. A flag missing there would
// let its value ("--timeout --print-prompt") pass for the read-only
// --print-prompt flag while the CLI launches.
func TestDispatchValueFlagsKnownToHooks(t *testing.T) {
	typ := reflect.TypeOf(DispatchCmd{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.Type.Kind() == reflect.Bool {
			continue
		}
		name := f.Tag.Get("name")
		if name == "" {
			name = kebab(f.Name)
		}
		if !hooks.DispatchValueFlag("--" + name) {
			t.Errorf("dispatch flag --%s takes a value but hooks.DispatchValueFlag does not know it", name)
		}
		if short := f.Tag.Get("short"); short != "" && !hooks.DispatchValueFlag("-"+short) {
			t.Errorf("dispatch flag -%s takes a value but hooks.DispatchValueFlag does not know it", short)
		}
	}
	if typ, ok := typ.FieldByName("PrintPrompt"); !ok || typ.Tag.Get("name") != "print-prompt" || typ.Type.Kind() != reflect.Bool {
		t.Error("DispatchCmd.PrintPrompt is not the bool --print-prompt the hooks recognise")
	}
}

// kebab is Kong's default flag name for a field: CamelCase to kebab-case.
func kebab(s string) string {
	out := make([]byte, 0, len(s)+4)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if i > 0 {
				out = append(out, '-')
			}
			c += 'a' - 'A'
		}
		out = append(out, c)
	}
	return string(out)
}

// TestDispatchPrintPromptBinary runs `dispatch --print-prompt` end to end
// (tmux stubbed to fail, so a launch could not succeed either) and checks it
// prints the headed prompt and exits 0.
func TestDispatchPrintPromptBinary(t *testing.T) {
	bin := buildDispatchBinary(t)
	dir := t.TempDir()
	cmd := exec.Command(bin, "dispatch", "--print-prompt", "--agent", "general-purpose", "--prompt", "say hi", "--dir", dir)
	cmd.Dir = dir
	for _, e := range isolatedEnv(t) {
		if !strings.HasPrefix(e, "TMUX_PANE=") && !strings.HasPrefix(e, "AGENTCTL_") || strings.HasPrefix(e, "AGENTCTL_RUNTIME_DIR=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("dispatch --print-prompt: %v\nstderr: %s", err, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"=== dispatch preview: nothing was launched ===", "agent:      general-purpose", "mode:       adhoc",
		"=== system prompt ===", "## agentctl Runtime Environment", "=== first message ===", "say hi",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Dispatched") {
		t.Errorf("output reports a launch:\n%s", out)
	}
}

// TestDispatchPrintPromptValueRefused checks a --print-prompt=false added
// after the bare flag (which Kong would let win) is refused before anything
// launches.
func TestDispatchPrintPromptValueRefused(t *testing.T) {
	bin := buildDispatchBinary(t)
	dir := t.TempDir()
	cmd := exec.Command(bin, "dispatch", "--print-prompt", "--agent", "general-purpose", "--prompt", "say hi", "--dir", dir, "--print-prompt=false")
	cmd.Dir = dir
	cmd.Env = isolatedEnv(t)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err == nil {
		t.Fatalf("dispatch with --print-prompt=false succeeded:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "--print-prompt takes no value") {
		t.Errorf("stderr = %q", stderr.String())
	}
	if out := stdout.String(); strings.Contains(out, "Dispatched") || strings.Contains(out, "=== system prompt ===") {
		t.Errorf("stdout = %q, want nothing", out)
	}
}
