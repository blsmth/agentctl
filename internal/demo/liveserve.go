package demo

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/pidfile"
)

// A live phone (phone.live) needs the terminal and the phone to share one
// world: the hooks open remote approvals on the running agentctl serve, and
// the phone answers them there. So for such a scene `up` starts the real
// `agentctl serve` from the demo binary, against the demo's own state dir,
// listening on 127.0.0.1 only (a free port) and accepting only loopback
// clients; the seeder pairs one device for the Playwright driver.

// servePIDFile mirrors serve.PIDFile (the demo package does not import
// serve).
const servePIDFile = "serve.pid"

// liveServeConfig is serve's config for a live phone: loopback only, write
// endpoints on (answering an approval is a write), nothing that keeps the
// machine awake or reaches the network.
func liveServeConfig() config.ServeConfig {
	off := false
	return config.ServeConfig{
		Listen:     "127.0.0.1:0",
		AllowCIDRs: []string{"127.0.0.1/32"},
		AllowWrite: true,
		KeepAwake:  &off,
	}
}

// LivePhone is what `up` records about a live phone's server, in
// <root>/phone.json: the app's URL, and the device the driver uses.
type LivePhone struct {
	URL    string `json:"url"`
	Cookie string `json:"cookie,omitempty"`
	Token  string `json:"token,omitempty"`
}

// PhoneFile is where up records the live phone.
func (l Layout) PhoneFile() string { return filepath.Join(l.Root, "phone.json") }

// WriteLivePhone records the live phone (0600: it holds a device token).
func WriteLivePhone(l Layout, p LivePhone) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(l.PhoneFile(), append(data, '\n'), 0o600)
}

// ReadLivePhone reads what up recorded.
func ReadLivePhone(l Layout) (LivePhone, error) {
	var p LivePhone
	data, err := os.ReadFile(l.PhoneFile())
	if err != nil {
		return p, fmt.Errorf("reading live phone record (run `just demo` first): %w", err)
	}
	return p, json.Unmarshal(data, &p)
}

// serveBannerRE finds the port in serve's startup banner.
var serveBannerRE = regexp.MustCompile(`listening on https://\S+?:(\d+)/?\s`)

// serveStartWait bounds how long up waits for serve's banner.
const serveStartWait = 30 * time.Second

// startLiveServe starts `agentctl serve` in the demo world, detached, and
// returns the app's loopback URL. Its output goes to <tmp>/serve.out; it
// is stopped by Reset and Down.
func startLiveServe(l Layout, sock string) (string, error) {
	if s := filepath.Join(l.ServeDir(), controlSocket); len(s) >= 100 {
		return "", fmt.Errorf("serve's control socket path is too long for a unix socket (%d chars); use a shorter AGENTCTL_DEMO_ROOT", len(s))
	}
	outPath := filepath.Join(l.Tmp(), "serve.out")
	out, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer func() { _ = out.Close() }()
	cmd := exec.Command(l.Agentctl(), "serve")
	cmd.Dir = l.Home()
	cmd.Env = l.Env(sock)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("starting agentctl serve: %w", err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	deadline := time.Now().Add(serveStartWait)
	for time.Now().Before(deadline) {
		data, _ := os.ReadFile(outPath)
		if m := serveBannerRE.FindSubmatch(data); m != nil {
			return "https://127.0.0.1:" + string(m[1]), nil
		}
		select {
		case <-exited:
			return "", fmt.Errorf("agentctl serve exited: %s", lastLines(string(data), 5))
		case <-time.After(200 * time.Millisecond):
		}
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	return "", fmt.Errorf("agentctl serve did not report its address within %s (see %s)", serveStartWait, outPath)
}

// stopLiveServe stops the demo's agentctl serve, if one runs (pidfile and
// command line checked, so nothing else is ever signalled).
func stopLiveServe(l Layout) {
	pid, ok := pidfile.Running(l.ServeDir(), servePIDFile, "serve")
	if !ok {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	for range 30 {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

// lastLines is the last n lines of s.
func lastLines(s string, n int) string {
	lines := regexp.MustCompile(`\r?\n`).Split(s, -1)
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	out := ""
	for i, l := range lines {
		if i > 0 {
			out += " | "
		}
		out += l
	}
	return out
}
