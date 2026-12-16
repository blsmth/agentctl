package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCronInstallSystemd(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "cron")
	home := t.TempDir()
	var calls []string
	env := cronInstallEnv{
		goos:     "linux",
		exe:      func() (string, error) { return "/home/me/.local/bin/agentctl", nil },
		lookPath: func(string) (string, error) { return "", errors.New("not found") },
		stateDir: func() (string, error) { return stateDir, nil },
		home:     func() (string, error) { return home, nil },
		user:     func() string { return "me" },
		systemctl: func(name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			if name == "loginctl" {
				return []byte("Linger=no\n"), nil
			}
			return nil, nil
		},
	}
	var out bytes.Buffer
	if err := env.install(&out); err != nil {
		t.Fatal(err)
	}
	unitDir := filepath.Join(home, ".config/systemd/user")
	svc, err := os.ReadFile(filepath.Join(unitDir, "agentctl-cron.service"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Type=oneshot", "ExecStart=/home/me/.local/bin/agentctl cron tick", "KillMode=process",
		"Environment=PATH=/home/me/.local/bin:/opt/homebrew/bin", "Environment=LANG=C.UTF-8", "WorkingDirectory=" + stateDir} {
		if !strings.Contains(string(svc), want) {
			t.Errorf("service missing %q:\n%s", want, svc)
		}
	}
	timer, err := os.ReadFile(filepath.Join(unitDir, "agentctl-cron.timer"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"OnCalendar=*-*-* *:*:00", "Persistent=false", "WantedBy=timers.target"} {
		if !strings.Contains(string(timer), want) {
			t.Errorf("timer missing %q:\n%s", want, timer)
		}
	}
	wantCalls := []string{"systemctl --user daemon-reload", "systemctl --user enable --now agentctl-cron.timer", "loginctl show-user me -p Linger"}
	if !slices.Equal(calls, wantCalls) {
		t.Errorf("calls = %q, want %q", calls, wantCalls)
	}
	if !strings.Contains(out.String(), "sudo loginctl enable-linger me") {
		t.Errorf("no linger hint in %q", out.String())
	}

	calls = nil
	out.Reset()
	if err := env.uninstall(&out); err != nil {
		t.Fatal(err)
	}
	if len(calls) < 1 || calls[0] != "systemctl --user disable --now agentctl-cron.timer" {
		t.Errorf("uninstall calls = %q", calls)
	}
	for _, f := range []string{"agentctl-cron.service", "agentctl-cron.timer"} {
		if _, err := os.Stat(filepath.Join(unitDir, f)); !os.IsNotExist(err) {
			t.Errorf("%s still exists (%v)", f, err)
		}
	}
}
