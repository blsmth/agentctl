package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/blsmth/agentctl/internal/demo"
	"github.com/blsmth/agentctl/internal/serve"
)

var appURLRE = regexp.MustCompile(`^devserver: app\s+(http://\S+)/$`)

// runPhoneShot serves the scene's fleet on the dev server (loopback, free
// port, no tmux or real state) and plays its phone steps with Playwright. It
// runs from the repo root and always stops the server.
func runPhoneShot(args []string) error {
	var c common
	fs := flag.NewFlagSet("phone-shot", flag.ExitOnError)
	c.register(fs)
	out := fs.String("out", "", "output path without extension (default demo/out/<scene>)")
	if err := parse(fs, args); err != nil {
		return err
	}
	path, err := c.scenePath()
	if err != nil {
		return err
	}
	s, err := demo.LoadScene(path)
	if err != nil {
		return err
	}
	if s.Phone != nil && s.Phone.Live {
		return fmt.Errorf("scene %s has a live phone (phone.live): it plays alongside the terminal, so render it with `just demo-shot %s`", s.Name, s.Name)
	}
	base, err := outBase(*out, s.Name)
	if err != nil {
		return err
	}
	plan, outs, err := demo.BuildPhonePlan(s, base)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "agentctl-phone-shot-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	planFile := filepath.Join(tmp, "plan.json")
	data, err := plan.JSON()
	if err != nil {
		return err
	}
	if err := os.WriteFile(planFile, data, 0o600); err != nil {
		return err
	}

	dev := filepath.Join(tmp, "devserver")
	build := exec.Command("go", "build", "-o", dev, "./internal/serve/servetest/devserver")
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		return fmt.Errorf("building the dev server: %w", err)
	}
	fixtures, err := filepath.Abs(c.fixtures)
	if err != nil {
		return err
	}
	url, stop, err := startDevserver(dev, path, fixtures)
	if err != nil {
		return err
	}
	defer stop()

	if err := phoneDriver(url, planFile).Run(); err != nil {
		return fmt.Errorf("driving the phone app: %w", err)
	}
	for _, p := range outs {
		fmt.Println(p)
	}
	return nil
}

// e2eDir is the Playwright install the phone driver uses (run from the
// repo root).
var e2eDir = filepath.Join("internal", "serve", "e2e")

// phoneDriver is the Playwright driver (shot.mjs) for a plan against url.
func phoneDriver(url, planFile string) *exec.Cmd {
	node := exec.Command("node", filepath.Join(e2eDir, "shot.mjs"), url, planFile)
	node.Env = vhsEnv()
	node.Stdout, node.Stderr = os.Stderr, os.Stderr
	return node
}

// checkPlaywright reports a missing Playwright install with the command
// that installs it.
func checkPlaywright() error {
	if _, err := os.Stat(filepath.Join(e2eDir, "node_modules", "@playwright", "test")); err != nil {
		return fmt.Errorf("the live phone needs Playwright: run `just demo-phone-shot hub` once, or `cd %s && npm ci && npx playwright install webkit`", e2eDir)
	}
	return nil
}

// pairLivePhone pairs a device on the demo's agentctl serve (straight into
// its device store, which the server re-reads) and records its cookie for
// the driver.
func pairLivePhone(l demo.Layout) (demo.LivePhone, error) {
	p, err := demo.ReadLivePhone(l)
	if err != nil {
		return p, err
	}
	store, err := serve.OpenDeviceStore(l.ServeDir())
	if err != nil {
		return p, fmt.Errorf("opening the demo serve's device store: %w", err)
	}
	_, token, err := store.Add("demo-phone", time.Now())
	if err != nil {
		return p, fmt.Errorf("pairing the demo phone: %w", err)
	}
	p.Cookie, p.Token = serve.DeviceCookie, token
	return p, demo.WriteLivePhone(l, p)
}

// startLivePhone writes the scene's live phone plan and starts its driver;
// the caller waits for it after the terminal recording.
func startLivePhone(l demo.Layout, s *demo.Scene, m *demo.Manifest, base string) (*exec.Cmd, []string, error) {
	if err := checkPlaywright(); err != nil {
		return nil, nil, err
	}
	p, err := demo.ReadLivePhone(l)
	if err != nil {
		return nil, nil, err
	}
	if p.Token == "" {
		return nil, nil, fmt.Errorf("the demo phone is not paired (re-run `just demo`)")
	}
	plan, outs, err := demo.BuildPhonePlan(s, base)
	if err != nil {
		return nil, nil, err
	}
	plan.LivePlan(p.Cookie, p.Token, m)
	data, err := plan.JSON()
	if err != nil {
		return nil, nil, err
	}
	planFile := filepath.Join(l.Tmp(), s.Name+"-phone-plan.json")
	if err := os.WriteFile(planFile, data, 0o600); err != nil {
		return nil, nil, err
	}
	cmd := phoneDriver(p.URL, planFile)
	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("starting the phone driver: %w", err)
	}
	return cmd, outs, nil
}

// startDevserver runs the dev server on scene and returns its base URL and a
// stop function that ends it.
func startDevserver(bin, scene, fixtures string) (string, func(), error) {
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, bin, "-addr", "127.0.0.1:0", "-scene", scene, "-fixtures", fixtures)
	cmd.Env = vhsEnv()
	cmd.Stderr = os.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return "", nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return "", nil, fmt.Errorf("starting the dev server: %w", err)
	}
	stop := func() {
		cancel()
		_ = cmd.Wait()
	}
	urls := make(chan string, 1)
	go func() {
		defer close(urls)
		sc := bufio.NewScanner(stdout)
		sent := false
		for sc.Scan() { // keep draining so the server never blocks on stdout
			if m := appURLRE.FindStringSubmatch(sc.Text()); m != nil && !sent {
				urls <- m[1]
				sent = true
			}
		}
	}()
	select {
	case u, ok := <-urls:
		if !ok {
			stop()
			return "", nil, fmt.Errorf("the dev server exited before printing its URL")
		}
		return u, stop, nil
	case <-time.After(30 * time.Second):
		stop()
		return "", nil, fmt.Errorf("the dev server did not print its URL within 30s")
	}
}
