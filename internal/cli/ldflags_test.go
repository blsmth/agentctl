package cli

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestLdflagsVersionStamp guards the justfile and .goreleaser.yaml ldflags:
// they stamp main.version/commit/date in the root stub, which hands them to
// Main. The linker ignores an -X naming a missing symbol, so a moved var would
// silently turn every release into "dev".
func TestLdflagsVersionStamp(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	bin := filepath.Join(t.TempDir(), "agentctl-ldflags")
	build := exec.Command("go", "build",
		"-ldflags", "-X main.version=9.9.9-test -X main.commit=abc1234 -X main.date=2026-01-02",
		"-o", bin, modulePath)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	out, err := hermeticCmd(t, bin, "version").Output()
	if err != nil {
		t.Fatalf("agentctl version: %v", err)
	}
	for _, want := range []string{"9.9.9-test", "abc1234", "2026-01-02"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("version output %q does not contain %q", out, want)
		}
	}
}
