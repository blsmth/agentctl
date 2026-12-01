package demo

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/blsmth/agentctl/internal/claude"
	"github.com/blsmth/agentctl/internal/paths"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// claudeShim is the demo's `claude` on PATH: it hands every argument to the
// seed binary's hidden claude-stub subcommand, so a window launched from the
// hub (or by dispatch) shows a live Claude Code start screen and never runs,
// or reaches, the real claude. It points the stub at the storyboard dir,
// where the scene's worker scripts are.
func claudeShim(self, storyboard string) string {
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	return fmt.Sprintf("#!/bin/sh\n%s=%s exec %s claude-stub \"$@\"\n", storyboardEnv, q(storyboard), q(self))
}

// stubArgs is what the stub reads from claude's command line.
type stubArgs struct {
	mode      string // bare, or auto for any --permission-mode but default
	sessionID string // --session-id
	agent     string // --agent
	prompt    string // the positional prompt a worker dispatch passes
}

// claudeBoolFlags are the claude flags that take no value; every other flag
// is taken to take one.
var claudeBoolFlags = map[string]bool{
	"--fork-session": true, "--continue": true, "-c": true, "--verbose": true,
	"--dangerously-skip-permissions": true, "--ide": true,
}

func parseStubArgs(args []string) stubArgs {
	a := stubArgs{mode: "bare"}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			if i+1 < len(args) {
				a.prompt = args[len(args)-1]
			}
			return a
		case !strings.HasPrefix(arg, "-"):
			a.prompt = arg
			continue
		case claudeBoolFlags[arg] || strings.Contains(arg, "="):
			continue
		}
		if i+1 >= len(args) {
			break
		}
		val := args[i+1]
		i++
		switch arg {
		case "--permission-mode":
			if val != "default" {
				a.mode = "auto"
			}
		case "--session-id":
			a.sessionID = val
		case "--agent":
			a.agent = val
		}
	}
	return a
}

// stubPrompt is the prompt as the stub's transcript shows it: its first
// paragraph that is not a markdown heading or agentctl's launch-facts line
// (a dispatch's first message opens with "## Task"), at most 240 characters
// (a dispatch prompt runs on for pages).
func stubPrompt(prompt string) string {
	var p string
	for _, para := range strings.Split(strings.TrimSpace(prompt), "\n\n") {
		para = strings.TrimSpace(para)
		if para == "" || strings.HasPrefix(para, "#") || strings.HasPrefix(para, "[agentctl launch facts") {
			continue
		}
		p = para
		break
	}
	p = strings.Join(strings.Fields(p), " ")
	if r := []rune(p); len(r) > 240 {
		p = string(r[:239]) + "…"
	}
	return p
}

// RunClaudeStub draws a fresh Claude Code start screen (banner, empty
// prompt, footer) for the current directory and blocks until killed. It
// fires the SessionStart hook so the window's row is idle rather than
// unknown. Started with a prompt (a worker dispatch) it shows the prompt and
// fires UserPromptSubmit; then, when a scene worker script matches the
// dispatch (agent, prompt, project), it plays the script and ends in the
// script's end state, else it stays working, its spinner counting up, under
// a short title cut from the prompt. It makes no network call and starts no
// program but agentctl's hooks and tmux.
func RunClaudeStub(args []string, agentctl string) error {
	a := parseStubArgs(args)
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getting working directory: %w", err)
	}
	sid := a.sessionID
	if sid == "" {
		sid = SessionID("stub/" + cwd + "/" + os.Getenv("TMUX_PANE"))
	}
	home, _ := os.UserHomeDir()
	launch := workerLaunch{agent: a.agent, project: projectOf(home, cwd), prompt: a.prompt}
	sb := os.Getenv(storyboardEnv)
	scripts, err := readWorkers(sb)
	if err != nil {
		return err
	}
	script, scripted := matchWorker(scripts, launch)
	scripted = scripted && stubPrompt(a.prompt) != ""
	w := Window{Mode: a.mode, State: "idle", Model: "claude-opus-5-5"}
	if scripted {
		w.Model, w.Permission, w.Title = script.Model, script.Permission, script.Title
		if script.PR > 0 {
			// The script's own `gh pr create` opens this PR.
			_ = os.Setenv(prEnv, strconv.Itoa(script.PR))
		}
	}
	spec := PaneSpec{Window: w, WorkDir: cwd, SessionID: sid, Agentctl: agentctl,
		Project: launch.project, Storyboard: sb, LogPath: stubLogPath(cwd, sid)}
	if agentctl != "" {
		// The worker's own record (title, PR) is written like the hooks
		// write it: through the runtime dir dispatch pinned in the env.
		paths.Init(cwd)
		windowstate.Init()
	}
	p := newPane(spec)
	restore := quietTerminal(int(os.Stdin.Fd()))
	defer restore()
	fmt.Fprint(p.out, "\x1b[?25l")
	p.draw()
	if agentctl != "" {
		fireSessionStart(agentctl, spec)
	}
	if scripted {
		if id := ownWindow(); id != "" {
			_ = writeStarted(sb, workerStarted{Key: script.Key, WindowID: id})
		}
	}
	if prompt := stubPrompt(a.prompt); prompt != "" {
		p.sleep(workerStartPause)
		if scripted {
			go p.playWorker(script, a.prompt)
		} else {
			p.startWorking(prompt)
		}
	}
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	go func() { _, _ = io.Copy(io.Discard, os.Stdin) }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-winch:
			p.draw()
		case <-tick.C:
			if p.playing() {
				p.draw()
			}
		}
	}
}

// stubLogPath is where Claude Code would write the session's transcript:
// under CLAUDE_CONFIG_DIR (the demo account), else ~/.claude.
func stubLogPath(cwd, sid string) string {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".claude")
	}
	return claude.LogPathIn(dir, cwd, sid)
}

// startWorking shows prompt as submitted, fires UserPromptSubmit and gives
// the window a short title cut from the prompt (titles are off in the demo,
// and the raw dispatch prompt makes a poor hub row); the turn never
// finishes.
func (p *pane) startWorking(prompt string) {
	p.mu.Lock()
	p.beginTurnLocked(Entry{User: prompt})
	p.mu.Unlock()
	p.draw()
	if p.spec.Agentctl == "" {
		return
	}
	p.submit(prompt)
	if title := fallbackTitle(prompt); title != "" {
		p.hooks.Record(func(ws *windowstate.WindowState) {
			if ws.ShortTitle.Title == "" {
				ws.ShortTitle = windowstate.ShortTitle{Title: title, At: p.now(), Final: true}
			}
		})
	}
}

// ownWindow is the tmux window ID of this pane (TMUX_PANE), or "" outside
// tmux.
func ownWindow() string {
	pane := os.Getenv("TMUX_PANE")
	if pane == "" {
		return ""
	}
	out, err := exec.Command("tmux", "display-message", "-p", "-t", pane, "#{window_id}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// fireSessionStart feeds the real SessionStart hook, as Claude Code does.
// Best effort: a failure only leaves the row as it would be without it.
func fireSessionStart(agentctl string, spec PaneSpec) {
	execHooks{agentctl: agentctl, dir: spec.WorkDir}.Fire("hook-session-start", map[string]any{
		"session_id":      spec.SessionID,
		"cwd":             spec.WorkDir,
		"hook_event_name": "SessionStart",
		"source":          "startup",
	})
}
