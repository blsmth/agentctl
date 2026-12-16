package cmd

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/blsmth/agentctl/internal/cron"
	"github.com/blsmth/agentctl/internal/cronedit"
	"github.com/blsmth/agentctl/internal/launchd"
	"github.com/blsmth/agentctl/internal/selfpath"
	"github.com/blsmth/agentctl/internal/shellquote"
	"github.com/blsmth/agentctl/internal/systemd"
)

// CronLaunchdLabel is the LaunchAgent label of the cron ticker.
const CronLaunchdLabel = cron.LaunchdLabel

// cronTickInterval is the launchd StartInterval, in seconds.
const cronTickInterval = 60

// cronLaunchdLog captures the ticker's stdout/stderr, under the cron dir.
const cronLaunchdLog = "launchd.log"

// cronFallbackPath is appended to the ticker's PATH after the directories of
// the binaries it needs, so system tools (git, sh) resolve too.
var cronFallbackPath = []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"}

// cronInstallEnv is the install/uninstall seam: no test may exec launchctl
// or resolve the real binary.
type cronInstallEnv struct {
	goos     string
	exe      func() (string, error)
	lookPath func(string) (string, error)
	stateDir func() (string, error)
	agent    func() (launchd.Agent, error)
	// home, systemctl and user serve the Linux systemd units; crontab asks
	// for the crontab line instead (--crontab).
	home      func() (string, error)
	systemctl systemd.Runner
	user      func() string
	crontab   bool
}

var defaultCronInstallEnv = cronInstallEnv{
	goos:     runtime.GOOS,
	exe:      cronExe,
	lookPath: exec.LookPath,
	stateDir: cron.Dir,
	agent:    launchd.NewAgent,
	home:     os.UserHomeDir,
	// systemctl is set per call by RunCronInstall/RunCronUninstall.
	user: currentUser,
}

// cronExe is the installed agentctl binary; a temporary (go run / go test)
// binary is refused because it would vanish.
func cronExe() (string, error) {
	exe, err := selfpath.Spawnable()
	if err != nil {
		return "", fmt.Errorf("locating executable: %w", err)
	}
	if selfpath.IsEphemeral(exe) {
		return "", fmt.Errorf("refusing to install a temporary binary (%s): install agentctl first", exe)
	}
	return exe, nil
}

// cronPlistExists reports whether the LaunchAgent plist is on disk. Off
// macOS it cannot tell and reports true.
func cronPlistExists() bool { return cronedit.SchedulerInstalled() }

// cronServiceUnit is the oneshot service the timer fires: `agentctl cron
// tick` with the same PATH as the LaunchAgent. KillMode=process keeps the
// tmux server a tick starts alive when the oneshot exits.
func (e cronInstallEnv) cronServiceUnit(exe, dir string) string {
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=agentctl cron tick\n\n[Service]\nType=oneshot\n")
	fmt.Fprintf(&b, "ExecStart=%s cron tick\n", systemdQuote(exe))
	fmt.Fprintf(&b, "WorkingDirectory=%s\n", systemdQuote(dir))
	fmt.Fprintf(&b, "Environment=%s\n", systemdQuote("PATH="+e.tickPath(exe)))
	b.WriteString("Environment=LANG=C.UTF-8\nEnvironment=LC_ALL=C.UTF-8\n")
	fmt.Fprintf(&b, "StandardOutput=append:%s\nStandardError=inherit\n", filepath.Join(dir, cronLaunchdLog))
	b.WriteString("KillMode=process\n")
	return b.String()
}

// cronTimerUnit fires the service at the top of every minute.
func cronTimerUnit() string {
	return "[Unit]\nDescription=agentctl cron tick every minute\n\n[Timer]\nOnCalendar=*-*-* *:*:00\nPersistent=false\nUnit=" +
		cron.SystemdServiceFile + "\n\n[Install]\nWantedBy=timers.target\n"
}

// systemdQuote quotes a unit-file word that holds whitespace or quotes.
func systemdQuote(s string) string {
	if !strings.ContainsAny(s, " \t\"'\\") {
		return s
	}
	return strconv.Quote(s)
}

// tickPath builds the ticker's PATH: the directories of the agentctl binary
// and of claude, tmux and gh as resolved now, then the system fallbacks.
func (e cronInstallEnv) tickPath(exe string) string {
	var dirs []string
	add := func(d string) {
		if d != "" && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	add(filepath.Dir(exe))
	for _, bin := range []string{"claude", "tmux", "gh"} {
		if p, err := e.lookPath(bin); err == nil {
			add(filepath.Dir(p))
		}
	}
	for _, d := range cronFallbackPath {
		add(d)
	}
	return strings.Join(dirs, ":")
}

// tickJob is the LaunchAgent: `agentctl cron tick` every 60s and at load,
// from the cron state dir, with a UTF-8 locale (#69).
func (e cronInstallEnv) tickJob(exe, dir string) launchd.Job {
	return launchd.Job{
		Label:            CronLaunchdLabel,
		ProgramArguments: []string{exe, "cron", "tick"},
		RunAtLoad:        true,
		StartInterval:    cronTickInterval,
		WorkingDirectory: dir,
		LogPath:          filepath.Join(dir, cronLaunchdLog),
		Env: []launchd.EnvVar{
			{Key: "PATH", Value: e.tickPath(exe)},
			{Key: "LANG", Value: launchd.UTF8Locale},
			{Key: "LC_ALL", Value: launchd.UTF8Locale},
		},
	}
}

// crontabLine is the non-macOS equivalent of the LaunchAgent.
func (e cronInstallEnv) crontabLine(exe, dir string) string {
	return fmt.Sprintf("* * * * * cd %s && PATH=%s LANG=%s LC_ALL=%s %s cron tick >> %s 2>&1",
		shellquote.Quote(dir), shellquote.Quote(e.tickPath(exe)), launchd.UTF8Locale, launchd.UTF8Locale,
		shellquote.Quote(exe), shellquote.Quote(filepath.Join(dir, cronLaunchdLog)))
}

// RunCronInstall installs the ticker LaunchAgent (macOS), the systemd timer
// (Linux), or prints a crontab line (other systems, or crontab=true).
func RunCronInstall(w io.Writer, crontab bool) error {
	e := defaultCronInstallEnv
	e.crontab = crontab
	e.systemctl = systemd.ExecRunner
	return e.install(w)
}

func (e cronInstallEnv) install(w io.Writer) error {
	exe, err := e.exe()
	if err != nil {
		return err
	}
	dir, err := e.stateDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	if e.goos == "linux" && !e.crontab {
		return e.installSystemd(w, exe, dir)
	}
	if e.goos != "darwin" {
		fmt.Fprintln(w, "# Add this line with `crontab -e`:")
		fmt.Fprintln(w, e.crontabLine(exe, dir))
		return nil
	}
	a, err := e.agent()
	if err != nil {
		return err
	}
	path, err := a.Install(CronLaunchdLabel, e.tickJob(exe, dir).Plist())
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Installed %s\nagentctl cron tick now runs every %ds. Logs: %s\n", path, cronTickInterval, filepath.Join(dir, cronLaunchdLog))
	return nil
}

// RunCronUninstall removes the ticker LaunchAgent.
func RunCronUninstall(w io.Writer) error {
	e := defaultCronInstallEnv
	e.systemctl = systemd.ExecRunner
	return e.uninstall(w)
}

func (e cronInstallEnv) installSystemd(w io.Writer, exe, dir string) error {
	home, err := e.home()
	if err != nil {
		return err
	}
	paths, err := systemd.Install(e.systemctl, home, map[string]string{
		cron.SystemdServiceFile: e.cronServiceUnit(exe, dir),
		cron.SystemdTimerFile:   cronTimerUnit(),
	}, cron.SystemdTimerFile)
	if err != nil {
		return err
	}
	slices.Sort(paths)
	fmt.Fprintf(w, "Installed %s\nagentctl cron tick now runs every minute. Logs: %s\n", strings.Join(paths, ", "), filepath.Join(dir, cronLaunchdLog))
	printLinger(w, e.systemctl, e.user())
	return nil
}

func (e cronInstallEnv) uninstall(w io.Writer) error {
	if e.goos == "linux" {
		home, err := e.home()
		if err != nil {
			return err
		}
		if err := systemd.Uninstall(e.systemctl, home, []string{cron.SystemdTimerFile}, []string{cron.SystemdTimerFile, cron.SystemdServiceFile}); err != nil {
			return err
		}
		fmt.Fprintf(w, "Removed %s and %s\nIf you used --crontab, also remove the `agentctl cron tick` line with `crontab -e`.\n",
			systemd.UnitPath(home, cron.SystemdTimerFile), systemd.UnitPath(home, cron.SystemdServiceFile))
		return nil
	}
	if e.goos != "darwin" {
		fmt.Fprintln(w, "Remove the `agentctl cron tick` line with `crontab -e`.")
		return nil
	}
	a, err := e.agent()
	if err != nil {
		return err
	}
	path, err := a.Uninstall(CronLaunchdLabel)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Removed %s\n", path)
	return nil
}
