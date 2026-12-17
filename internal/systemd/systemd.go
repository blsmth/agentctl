// Package systemd manages systemd user units for the Linux headless host:
// writing unit files and running systemctl/loginctl through an injectable
// runner, so no test execs a real binary.
package systemd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Runner runs an external command; a seam for tests.
type Runner func(name string, args ...string) ([]byte, error)

// ExecRunner runs the command for real.
func ExecRunner(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// UnitDir is ~/.config/systemd/user.
func UnitDir(home string) string { return filepath.Join(home, ".config", "systemd", "user") }

// UnitPath is the path of a user unit file, e.g. agentctl-serve.service.
func UnitPath(home, file string) string { return filepath.Join(UnitDir(home), file) }

// Ctl runs `systemctl --user args...` and wraps a failure with its output.
func Ctl(run Runner, args ...string) ([]byte, error) {
	out, err := run("systemctl", append([]string{"--user"}, args...)...)
	if err != nil {
		return out, fmt.Errorf("systemctl --user %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// Install writes the unit files (name -> content), reloads systemd and runs
// `enable --now` for each name in enable.
func Install(run Runner, home string, files map[string]string, enable ...string) ([]string, error) {
	if err := os.MkdirAll(UnitDir(home), 0o755); err != nil {
		return nil, fmt.Errorf("creating %s: %w", UnitDir(home), err)
	}
	var paths []string
	for name, content := range files {
		p := UnitPath(home, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return nil, fmt.Errorf("writing %s: %w", p, err)
		}
		paths = append(paths, p)
	}
	if _, err := Ctl(run, "daemon-reload"); err != nil {
		return paths, err
	}
	for _, name := range enable {
		if _, err := Ctl(run, "enable", "--now", name); err != nil {
			return paths, err
		}
	}
	return paths, nil
}

// Uninstall runs `disable --now` for each name in disable (errors for units
// that are not installed are ignored), removes the files and reloads.
func Uninstall(run Runner, home string, disable []string, files []string) error {
	for _, name := range disable {
		if _, err := os.Stat(UnitPath(home, name)); err != nil {
			continue
		}
		if _, err := Ctl(run, "disable", "--now", name); err != nil {
			return err
		}
	}
	for _, f := range files {
		if err := os.Remove(UnitPath(home, f)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("removing %s: %w", f, err)
		}
	}
	_, _ = Ctl(run, "daemon-reload")
	return nil
}

// Linger reports whether loginctl says lingering is on for the user. ok is
// false when it could not be determined.
func Linger(run Runner, user string) (on, ok bool) {
	out, err := run("loginctl", "show-user", user, "-p", "Linger")
	if err != nil {
		return false, false
	}
	return strings.TrimSpace(string(out)) == "Linger=yes", true
}

// LingerHint is the line printed when lingering is off.
func LingerHint(user string) string {
	return "Linger is off: services and tmux stop at logout. Run: sudo loginctl enable-linger " + user
}

// IsActive returns the `systemctl --user is-active` state of a unit
// (active, inactive, failed, ...). Its exit status is ignored.
func IsActive(run Runner, name string) string {
	out, _ := run("systemctl", "--user", "is-active", name)
	s := strings.TrimSpace(string(out))
	if s == "" {
		return "unknown"
	}
	return s
}
