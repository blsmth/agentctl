package cmd

import (
	"fmt"
	"io"
	"os"
	"os/user"
	"runtime"

	"github.com/blsmth/agentctl/internal/serve"
	"github.com/blsmth/agentctl/internal/servectl"
	"github.com/blsmth/agentctl/internal/systemd"
)

// serveGOOS and serveSystemctl are seams: tests pick the platform and never
// exec systemctl or loginctl.
var (
	serveGOOS      = runtime.GOOS
	serveSystemctl = systemd.Runner(systemd.ExecRunner)
)

// serveUnitFile is the systemd user unit file of agentctl serve.
const serveUnitFile = servectl.SystemdUnit + ".service"

// currentUser is the login name for loginctl.
func currentUser() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return "$USER"
}

// installServeSystemd writes the user unit, enables it and warns when
// lingering is off (services and tmux then stop at logout).
func installServeSystemd(w io.Writer, run systemd.Runner, home, login string, spec serve.ServiceSpec) error {
	paths, err := systemd.Install(run, home, map[string]string{serveUnitFile: serve.SystemdUnit(spec)}, servectl.SystemdUnit)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Installed %s\nagentctl serve is enabled and started, and restarts if it exits.\n", paths[0])
	printLinger(w, run, login)
	fmt.Fprintf(w, "Logs: journalctl --user -u %s, and %s/%s\nNext: agentctl serve pair\n", servectl.SystemdUnit, spec.Dir, serve.LogFile)
	return nil
}

func printLinger(w io.Writer, run systemd.Runner, login string) {
	if on, ok := systemd.Linger(run, login); ok && !on {
		fmt.Fprintln(w, systemd.LingerHint(login))
	}
}

func uninstallServeSystemd(w io.Writer, run systemd.Runner, home string) error {
	if err := systemd.Uninstall(run, home, []string{serveUnitFile}, []string{serveUnitFile}); err != nil {
		return err
	}
	fmt.Fprintf(w, "Removed %s\n", systemd.UnitPath(home, serveUnitFile))
	return nil
}

// printSystemdStatus adds the linger state and the unit's active state.
func printSystemdStatus(w io.Writer, run systemd.Runner, login string) {
	if on, ok := systemd.Linger(run, login); !ok {
		fmt.Fprintf(w, "linger:\tunknown\n")
	} else if on {
		fmt.Fprintf(w, "linger:\ton\n")
	} else {
		fmt.Fprintf(w, "linger:\toff (sudo loginctl enable-linger %s)\n", login)
	}
	fmt.Fprintf(w, "systemd unit:\t%s (%s)\n", servectl.SystemdUnit, systemd.IsActive(run, servectl.SystemdUnit))
}
