package servectl

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLinuxRunsSystemctl(t *testing.T) {
	var calls []string
	answering := false
	c := Controller{
		Dir:     t.TempDir(),
		GOOS:    "linux",
		Running: func(string) (int, bool) { return 0, false },
		URL: func(string) (string, error) {
			if answering {
				return "https://host:8443", nil
			}
			return "", errors.New("down")
		},
		Sleep: func(time.Duration) {},
		Wait:  time.Second,
		Systemd: func(name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			answering = len(args) > 1 && args[1] == "start"
			return nil, nil
		},
	}
	got, err := c.Start()
	if err != nil || got != "serve started at https://host:8443" {
		t.Fatalf("Start = %q, %v", got, err)
	}
	if _, err := c.StopAll(); err != nil {
		t.Fatal(err)
	}
	want := []string{"systemctl --user start agentctl-serve", "systemctl --user stop agentctl-serve"}
	if !slices.Equal(calls, want) {
		t.Errorf("calls = %q, want %q", calls, want)
	}
}

func TestLinuxSystemctlFailure(t *testing.T) {
	c := Controller{
		Dir:     t.TempDir(),
		GOOS:    "linux",
		Running: func(string) (int, bool) { return 0, false },
		URL:     func(string) (string, error) { return "", errors.New("down") },
		Systemd: func(string, ...string) ([]byte, error) { return []byte("boom"), errors.New("exit 1") },
	}
	if _, err := c.Start(); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("Start err = %v", err)
	}
	if _, err := c.StopAll(); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("StopAll err = %v", err)
	}
}
