package cronedit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/blsmth/agentctl/internal/cron"
	"github.com/blsmth/agentctl/internal/launchd"
)

func TestSchedulerInstalledFor(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if !schedulerInstalledFor("freebsd") {
		t.Error("unknown OS should report true")
	}
	if schedulerInstalledFor("linux") || schedulerInstalledFor("darwin") {
		t.Error("nothing installed yet")
	}
	timer := filepath.Join(home, ".config", "systemd", "user", cron.SystemdTimerFile)
	if err := os.MkdirAll(filepath.Dir(timer), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(timer, []byte("[Timer]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !schedulerInstalledFor("linux") {
		t.Error("timer file present: want installed")
	}
	plist := launchd.PlistPath(home, cron.LaunchdLabel)
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plist, []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !schedulerInstalledFor("darwin") {
		t.Error("plist present: want installed")
	}
}
