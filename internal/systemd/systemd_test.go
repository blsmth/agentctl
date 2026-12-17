package systemd

import (
	"errors"
	"testing"
)

func TestLinger(t *testing.T) {
	tests := []struct {
		out    string
		err    error
		on, ok bool
	}{
		{"Linger=yes\n", nil, true, true},
		{"Linger=no\n", nil, false, true},
		{"", errors.New("no loginctl"), false, false},
	}
	for _, tt := range tests {
		run := func(string, ...string) ([]byte, error) { return []byte(tt.out), tt.err }
		on, ok := Linger(run, "me")
		if on != tt.on || ok != tt.ok {
			t.Errorf("Linger(%q, %v) = %v, %v", tt.out, tt.err, on, ok)
		}
	}
}

func TestIsActive(t *testing.T) {
	// systemctl exits non-zero for inactive units but still prints the state.
	run := func(string, ...string) ([]byte, error) { return []byte("inactive\n"), errors.New("exit 3") }
	if got := IsActive(run, "x"); got != "inactive" {
		t.Errorf("got %q", got)
	}
	run = func(string, ...string) ([]byte, error) { return nil, errors.New("not found") }
	if got := IsActive(run, "x"); got != "unknown" {
		t.Errorf("got %q", got)
	}
}
