package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mdp/qrterminal/v3"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/pidfile"
	"github.com/blsmth/agentctl/internal/serve"
	"github.com/blsmth/agentctl/internal/servectl"
	"github.com/blsmth/agentctl/internal/tmux"
)

// RunServe runs agentctl serve in the foreground.
func RunServe(version string) error {
	return serve.Run(context.Background(), serve.RunOptions{Version: version, Out: os.Stdout})
}

// serveDir resolves and creates the serve state dir.
func serveDir() (string, error) {
	dir, err := serve.Dir()
	if err != nil {
		return "", err
	}
	return dir, serve.EnsureDir(dir)
}

// RunServeInstall installs agentctl serve as a launchd LaunchAgent (macOS)
// or prints a systemd user unit (elsewhere).
func RunServeInstall(w io.Writer) error {
	dir, err := serveDir()
	if err != nil {
		return err
	}
	spec, err := serve.CurrentServiceSpec(dir)
	if err != nil {
		return err
	}
	if serveGOOS != "darwin" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		return installServeSystemd(w, serveSystemctl, home, currentUser(), spec)
	}
	l, err := serve.NewLaunchd()
	if err != nil {
		return err
	}
	path, err := l.Install(spec)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Installed %s\nagentctl serve now runs at login and restarts if it exits.\n", path)
	fmt.Fprintf(w, "Logs: %s/%s\nNext: agentctl serve pair\n", dir, serve.LogFile)
	return nil
}

// RunServeUninstall removes the LaunchAgent.
func RunServeUninstall(w io.Writer) error {
	if serveGOOS != "darwin" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		return uninstallServeSystemd(w, serveSystemctl, home)
	}
	l, err := serve.NewLaunchd()
	if err != nil {
		return err
	}
	path, err := l.Uninstall()
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Removed %s\n", path)
	return nil
}

// RunServeStatus prints whether the server runs and the state on disk.
func RunServeStatus(w io.Writer) error {
	dir, err := serve.Dir()
	if err != nil {
		return err
	}
	return printServeStatus(w, dir, time.Now())
}

func printServeStatus(w io.Writer, dir string, now time.Time) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	st, err := serve.QueryStatus(dir)
	switch {
	case err == nil:
		fmt.Fprintf(tw, "running:\tyes (pid %d)\n", st.PID)
		printServeURLs(tw, st)
		fmt.Fprintf(tw, "version:\t%s\n", st.Version)
		fmt.Fprintf(tw, "started:\t%s\n", st.Started.Local().Format(time.RFC1123))
		if st.Pairing {
			fmt.Fprintf(tw, "pairing:\topen\n")
		}
		printPublicCertStatus(tw, st.PublicCert, now)
		printPushStatus(tw, st)
	case errors.Is(err, serve.ErrNotRunning):
		if pid, ok := pidfile.Running(dir, serve.PIDFile, "serve"); ok {
			fmt.Fprintf(tw, "running:\tpid %d, but the control socket does not answer\n", pid)
		} else {
			fmt.Fprintf(tw, "running:\tno\n")
		}
	default:
		fmt.Fprintf(tw, "running:\tunknown (%v)\n", err)
	}
	if servectl.PhoneOff(dir) {
		fmt.Fprintf(tw, "phone access:\toff (no notifications or app; artifact links work; agentctl serve start turns it on)\n")
	} else {
		fmt.Fprintf(tw, "phone access:\ton\n")
	}
	if store, err := serve.OpenDeviceStore(dir); err == nil {
		if list, err := store.List(); err == nil {
			fmt.Fprintf(tw, "devices:\t%d\n", len(list))
		}
	}
	if leaf, err := serve.ReadLeaf(dir); err == nil {
		days := int(leaf.NotAfter.Sub(now).Hours() / 24)
		fmt.Fprintf(tw, "cert expires:\t%s (%d days)\n", leaf.NotAfter.Local().Format("2006-01-02"), days)
	}
	if ca, err := serve.LoadCA(dir); err == nil {
		fmt.Fprintf(tw, "CA fingerprint:\t%s\n", ca.Fingerprint())
		if ca.Constrained() {
			fmt.Fprintf(tw, "CA constraints:\tlocal names only\n")
		} else {
			fmt.Fprintf(tw, "CA constraints:\tnone (run: agentctl serve ca rotate)\n")
		}
	} else {
		fmt.Fprintf(tw, "CA:\tnot created yet (agentctl serve creates it on first start)\n")
	}
	fmt.Fprintf(tw, "state dir:\t%s\n", dir)
	if serveGOOS == "linux" {
		printSystemdStatus(tw, serveSystemctl, currentUser())
	}
	return tw.Flush()
}

// printServeURLs writes the url row (the app's address: the public hostname
// while its certificate is valid) and, when that differs, a lan url row for
// devices paired on the LAN address.
func printServeURLs(w io.Writer, st serve.StatusInfo) {
	fmt.Fprintf(w, "url:\t%s\n", st.URL)
	if st.LANURL != "" && st.LANURL != st.URL {
		fmt.Fprintf(w, "lan url:\t%s (devices paired on the LAN address)\n", st.LANURL)
	}
}

// RunServePair asks the running server to open a pairing window and prints
// the pairing URLs and QR codes.
func RunServePair(w io.Writer, name string) error {
	dir, err := serve.Dir()
	if err != nil {
		return err
	}
	info, err := serve.RequestPairing(dir, name)
	if err != nil {
		return err
	}
	printPairing(w, info)
	return nil
}

// DefaultControllerScopes is `serve pair --scopes`'s default: every scope.
const DefaultControllerScopes = "read,act,approve,dispatch"

// ErrScopesNeedController is `serve pair --scopes` without --controller.
var ErrScopesNeedController = errors.New("--scopes needs --controller")

// RunServePairController asks the running server to open a controller
// pairing window for scopes (comma-separated) and prints what the other
// machine's agentctl needs to pair: code, URL and CA fingerprint.
func RunServePairController(w io.Writer, name, scopes string) error {
	list, err := serve.ParseScopes(scopes)
	if err != nil {
		return fmt.Errorf("--scopes: %w", err)
	}
	dir, err := serve.Dir()
	if err != nil {
		return err
	}
	info, err := serve.RequestControllerPairing(dir, name, list)
	if err != nil {
		return err
	}
	printControllerPairing(w, info)
	return nil
}

// printControllerPairing prints a controller pairing window: text only, no
// QR codes (the code is typed on another machine's command line).
func printControllerPairing(w io.Writer, info serve.PairInfo) {
	fmt.Fprintf(w, "Controller pairing open until %s (5 minutes, one controller).\n\n", info.Expires.Local().Format("15:04:05"))
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "code:\t%s\n", info.Code)
	fmt.Fprintf(tw, "scopes:\t%s\n", strings.Join(info.Scopes, ","))
	fmt.Fprintf(tw, "url:\t%s\n", info.URL)
	fmt.Fprintf(tw, "CA fingerprint:\t%s\n", info.Fingerprint)
	if info.PublicURL != "" {
		fmt.Fprintf(tw, "public url:\t%s (publicly trusted certificate: no fingerprint needed)\n", info.PublicURL)
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "\nOn the controller machine, pair with the code against the url, pinning the CA fingerprint.\nRevoke it later with: agentctl serve devices rm <name>\n")
}

// printPairing prints the pairing window. With a public PairURL (serve holds
// a valid public certificate) that comes first with its QR code and needs no
// CA install; the LAN address follows as text with the CA fingerprint and
// bootstrap URL. Otherwise it prints the LAN steps as before.
func printPairing(w io.Writer, info serve.PairInfo) {
	fmt.Fprintf(w, "Pairing open until %s (5 minutes, one device).\n\n", info.Expires.Local().Format("15:04:05"))
	if info.LANPairURL != "" {
		fmt.Fprintf(w, "Pair this device (public certificate: no CA install needed)\n  %s\n", info.PairURL)
		qrterminal.GenerateHalfBlock(info.PairURL, qrterminal.L, w)
		fmt.Fprintln(w)
		fmt.Fprintf(w, "Or pair on the LAN address (if the public name does not resolve, or for a device that uses the LAN address; needs the CA profile):\n")
		fmt.Fprintf(w, "  CA SHA-256 fingerprint: %s\n", info.Fingerprint)
		if info.BootstrapURL != "" {
			fmt.Fprintf(w, "  install the CA: %s\n", info.BootstrapURL)
		}
		fmt.Fprintf(w, "  pair: %s\n", info.LANPairURL)
		fmt.Fprintf(w, "\nThe code works once, on either address. A device paired on one address is not signed in on the other.\n")
		return
	}
	fmt.Fprintf(w, "CA SHA-256 fingerprint (check it in iOS Settings > General > About > Certificate Trust Settings):\n  %s\n\n", info.Fingerprint)
	if info.BootstrapURL != "" {
		fmt.Fprintf(w, "Step 1: install the CA (skip if this phone already trusts it)\n  %s\n", info.BootstrapURL)
		qrterminal.GenerateHalfBlock(info.BootstrapURL, qrterminal.L, w)
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "Step 2: pair this device\n  %s\n", info.PairURL)
	qrterminal.GenerateHalfBlock(info.PairURL, qrterminal.L, w)
}

// RunServeDevices lists paired devices.
func RunServeDevices(w io.Writer) error {
	dir, err := serve.Dir()
	if err != nil {
		return err
	}
	store, err := serve.OpenDeviceStore(dir)
	if err != nil {
		return err
	}
	list, err := store.List()
	if err != nil {
		return err
	}
	printDevices(w, list)
	return nil
}

func printDevices(w io.Writer, list []serve.Device) {
	if len(list) == 0 {
		fmt.Fprintln(w, "No paired devices. Run: agentctl serve pair")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tKIND\tSCOPES\tPAIRED\tLAST SEEN")
	for _, d := range list {
		seen := "never"
		if !d.LastSeen.IsZero() {
			seen = d.LastSeen.Local().Format("2006-01-02 15:04")
		}
		scopes := "-"
		if d.IsController() {
			scopes = strings.Join(d.Scopes, ",")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", d.ID, d.Name, d.Kind(), scopes, d.Created.Local().Format("2006-01-02 15:04"), seen)
	}
	_ = tw.Flush()
}

// RunServeDevicesRm revokes a device by id or name. The running server
// re-reads devices.json, so the revocation applies to its next request.
func RunServeDevicesRm(w io.Writer, ref string) error {
	dir, err := serve.Dir()
	if err != nil {
		return err
	}
	store, err := serve.OpenDeviceStore(dir)
	if err != nil {
		return err
	}
	d, err := store.Remove(ref)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Revoked %s (%s)\n", d.ID, d.Name)
	return nil
}

// RunServeCARotate replaces the CA (and with it the server certificate and
// every paired device). A running server is told to restart so it creates
// and serves the new CA immediately.
func RunServeCARotate(w io.Writer) error {
	dir, err := serveDir()
	if err != nil {
		return err
	}
	hostname, _ := os.Hostname()
	return rotateCA(w, dir, hostname, config.Load().Serve.Hostnames, time.Now())
}

func rotateCA(w io.Writer, dir, hostname string, hostnames []string, now time.Time) error {
	old := ""
	if ca, err := serve.LoadCA(dir); err == nil {
		old = ca.Fingerprint()
	}
	_, statusErr := serve.QueryStatus(dir)
	running := statusErr == nil
	ca, err := serve.RotateCA(dir, hostname, hostnames, !running, now)
	if err != nil {
		return err
	}
	if old != "" {
		fmt.Fprintf(w, "Old CA fingerprint: %s\n", old)
	}
	if running {
		if err := serve.RequestServerRestart(dir); err != nil {
			return fmt.Errorf("CA removed, but asking the server to restart failed (restart it yourself): %w", err)
		}
		ca = waitForCA(dir, 10*time.Second)
	}
	if ca != nil {
		fmt.Fprintf(w, "New CA fingerprint: %s\n", ca.Fingerprint())
	} else {
		fmt.Fprintln(w, "The new CA is created when agentctl serve next starts.")
	}
	fmt.Fprintln(w, "All paired devices were revoked. On each phone: delete the old agentctl profile (Settings > General > VPN & Device Management), then run `agentctl serve pair` and install the new profile.")
	return nil
}

// waitForCA polls for the CA the restarting server creates.
func waitForCA(dir string, timeout time.Duration) *serve.CA {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ca, err := serve.LoadCA(dir); err == nil {
			return ca
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil
}

// printPublicCertStatus prints the serve.public_hostname rows; nothing when
// the key is unset. While a valid certificate is held, the url row already
// shows the public address (printServeURLs).
func printPublicCertStatus(w io.Writer, pc *serve.PublicCertStatus, now time.Time) {
	if pc == nil {
		return
	}
	fmt.Fprintf(w, "public host:\t%s\n", pc.Hostname)
	if pc.Subject != "" {
		fmt.Fprintf(w, "public cert name:\t%s\n", pc.Subject)
	}
	state := pc.State
	switch pc.State {
	case serve.PublicCertValid:
		days := int(pc.Expires.Sub(now).Hours() / 24)
		state = fmt.Sprintf("valid, expires %s (%d days)", pc.Expires.Local().Format("2006-01-02"), days)
		if pc.Staging {
			state += ", Let's Encrypt staging: untrusted, not advertised"
		}
	case serve.PublicCertError:
		state = "error"
	}
	fmt.Fprintf(w, "public cert:\t%s\n", state)
	if pc.Error != "" {
		fmt.Fprintf(w, "public cert error:\t%s\n", pc.Error)
	}
}

// printPushStatus writes the push subscription and last-push lines.
func printPushStatus(w io.Writer, st serve.StatusInfo) {
	if len(st.PushDevices) == 0 {
		fmt.Fprintf(w, "push subscriptions:\t0\n")
	} else {
		fmt.Fprintf(w, "push subscriptions:\t%d (%s)\n", len(st.PushDevices), strings.Join(st.PushDevices, ", "))
	}
	if lp := st.LastPush; lp != nil {
		fmt.Fprintf(w, "last push:\t%s %s %s\n", lp.Time.Local().Format(time.RFC1123), lp.Kind, lp.Result)
	} else {
		fmt.Fprintf(w, "last push:\tnone since start\n")
	}
}

// serveController is the servectl.Controller the start/stop/toggle commands
// use; a variable so tests never reach launchctl.
var serveController = servectl.New

// serveDisplay shows a toggle result as a tmux message on client; a variable
// so tests do not talk to tmux.
var serveDisplay = tmux.DisplayMessageTo

// RunServeStart turns phone access on and starts agentctl serve when it is
// not running (see servectl.Controller.Start).
func RunServeStart(w io.Writer) error {
	return runServeAction(w, "", servectl.Controller.Start)
}

// RunServeStop turns phone access off, leaving serve running for artifact
// links (servectl.Controller.Stop); with all it stops the process until the
// next login (servectl.Controller.StopAll).
func RunServeStop(w io.Writer, all bool) error {
	return runServeAction(w, "", serveStopAction(all))
}

// serveStopAction picks the Controller method for `serve stop [--all]`.
func serveStopAction(all bool) func(servectl.Controller) (string, error) {
	if all {
		return servectl.Controller.StopAll
	}
	return servectl.Controller.Stop
}

// RunServeToggle turns phone access off, or on (starting serve when it is
// down). With client set (the prefix-key binding) the result is also shown
// as a tmux message on that client.
func RunServeToggle(w io.Writer, client string) error {
	return runServeAction(w, client, servectl.Controller.Toggle)
}

func runServeAction(w io.Writer, client string, act func(servectl.Controller) (string, error)) error {
	c, err := serveController()
	if err != nil {
		return err
	}
	msg, err := act(c)
	if client != "" {
		shown := msg
		if err != nil {
			shown = "serve: " + err.Error()
		}
		serveDisplay(client, shown)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(w, msg)
	return nil
}
