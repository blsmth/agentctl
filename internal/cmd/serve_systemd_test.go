package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/serve"
	"github.com/blsmth/agentctl/internal/systemd"
)

// init keeps every test in this package off the real systemctl/loginctl.
func init() {
	serveSystemctl = func(string, ...string) ([]byte, error) { return nil, errors.New("no systemd in tests") }
}

type fakeCtl struct {
	calls  []string
	linger string
}

func (f *fakeCtl) run(name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	switch {
	case name == "loginctl":
		return []byte("Linger=" + f.linger + "\n"), nil
	case slices.Contains(args, "is-active"):
		return []byte("active\n"), nil
	}
	return nil, nil
}

func TestServeInstallSystemd(t *testing.T) {
	spec := serve.ServiceSpec{Exe: "/home/me/.local/bin/agentctl", Dir: "/home/me/.local/state/agentctl/serve", Path: "/usr/bin"}
	for _, linger := range []string{"no", "yes"} {
		t.Run("linger "+linger, func(t *testing.T) {
			home := t.TempDir()
			f := &fakeCtl{linger: linger}
			var out bytes.Buffer
			if err := installServeSystemd(&out, f.run, home, "me", spec); err != nil {
				t.Fatal(err)
			}
			unit, err := os.ReadFile(filepath.Join(home, ".config/systemd/user/agentctl-serve.service"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(unit), "KillMode=process") {
				t.Errorf("unit lacks KillMode=process:\n%s", unit)
			}
			want := []string{"systemctl --user daemon-reload", "systemctl --user enable --now agentctl-serve", "loginctl show-user me -p Linger"}
			if !slices.Equal(f.calls, want) {
				t.Errorf("calls = %q, want %q", f.calls, want)
			}
			if got := strings.Contains(out.String(), "sudo loginctl enable-linger me"); got != (linger == "no") {
				t.Errorf("linger hint printed = %v with linger %s:\n%s", got, linger, out.String())
			}
		})
	}
}

func TestServeUninstallSystemd(t *testing.T) {
	home := t.TempDir()
	f := &fakeCtl{linger: "yes"}
	var out bytes.Buffer
	// Nothing installed: no systemctl disable, no error.
	if err := uninstallServeSystemd(&out, f.run, home); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(f.calls, "systemctl --user disable --now agentctl-serve.service") {
		t.Errorf("disabled a unit that is not installed: %q", f.calls)
	}
	if err := installServeSystemd(&out, f.run, home, "me", serve.ServiceSpec{Exe: "/bin/agentctl", Dir: "/tmp"}); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	if err := uninstallServeSystemd(&out, f.run, home); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) == 0 || f.calls[0] != "systemctl --user disable --now agentctl-serve.service" {
		t.Errorf("calls = %q", f.calls)
	}
	if _, err := os.Stat(systemd.UnitPath(home, serveUnitFile)); !os.IsNotExist(err) {
		t.Errorf("unit file still exists (%v)", err)
	}
}

func TestServeInstallSystemdFailure(t *testing.T) {
	run := func(name string, args ...string) ([]byte, error) {
		return []byte("Failed to connect to bus"), errors.New("exit status 1")
	}
	err := installServeSystemd(&bytes.Buffer{}, run, t.TempDir(), "me", serve.ServiceSpec{Exe: "/bin/agentctl", Dir: "/tmp"})
	if err == nil || !strings.Contains(err.Error(), "Failed to connect to bus") {
		t.Errorf("err = %v", err)
	}
}

func TestPrintSystemdStatus(t *testing.T) {
	var out bytes.Buffer
	printSystemdStatus(&out, (&fakeCtl{linger: "no"}).run, "me")
	for _, want := range []string{"linger:\toff (sudo loginctl enable-linger me)", "systemd unit:\tagentctl-serve (active)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %q", want, out.String())
		}
	}
}
