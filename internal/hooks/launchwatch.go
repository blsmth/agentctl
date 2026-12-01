package hooks

import (
	"fmt"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/harness"
	"github.com/blsmth/agentctl/internal/launchwatch"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/notify"
	"github.com/blsmth/agentctl/internal/panestate"
	"github.com/blsmth/agentctl/internal/tmux"
	"github.com/blsmth/agentctl/internal/windowstate"
	"github.com/blsmth/agentctl/internal/winname"
)

// Launch watcher timing: one pane read a second, for at most
// launchWatchFor. Claude Code draws the trust dialog within a second or two
// of starting; the deadline covers a slow start (cold npm cache, a loaded
// machine) without leaving watchers around.
const (
	launchWatchFor   = 90 * time.Second
	launchWatchEvery = time.Second
	// launchWatchMaxFails is how many failed pane reads in a row end the
	// watch: the window (or the tmux server) is gone.
	launchWatchMaxFails = 2
)

// trustNotificationType is the sendAlert type for a window stopped on the
// folder-trust dialog. It is gated by alert_config.blocked.
const trustNotificationType = "trust_prompt"

// launchWatchSeams are the clock and tmux reads LaunchWatch needs, as vars so
// tests need no tmux and no real time.
var (
	lwNow     = time.Now
	lwSleep   = time.Sleep
	lwPaneOf  = func(windowID string) string { return tmux.DisplayTarget(windowID, "#{pane_id}") }
	lwCapture = func(pane string) (string, error) { return tmux.CapturePaneByIDANSI(pane, 0) }
	lwSession = func(pane string) string { return tmux.DisplayTarget(pane, "#{session_name}") }
)

// LaunchWatch is the body of the hidden `agentctl launch-watch <windowID>`
// (spawned by internal/launchwatch right after a launch). Two things stop a
// launch before the harness loads any hooks, so a window stuck on either
// would otherwise sit as a quiet idle row: Claude Code's folder-trust dialog,
// and the agent program exiting at once (an unknown --agent, a failed fork),
// which leaves the launch script's "Launch failed ... Press Enter to close"
// screen up. LaunchWatch checks about once a second until the session starts
// (the window gets a SessionID), the window or its record goes away, or
// launchWatchFor passes:
//
//   - the launch log's exit-code line for this launch (launchwatch.ReadOutcome,
//     the script's explicit marker) or the failure screen in the pane:
//     reportLaunchFailure;
//   - the trust dialog, on a harness that shows one: reportTrustPrompt.
//
// Each is reported once and ends the watch. At the deadline with neither,
// the launch stays pending: a slow start is never called a failure.
//
// It never answers the dialog: trusting a folder is the human's call.
func LaunchWatch(windowID string) {
	deadline := lwNow().Add(launchWatchFor)
	pane := ""
	fails := 0
	for {
		if !windowstate.Exists(windowID) {
			logging.Debug("launch-watch: %s has no record, stopping", windowID)
			return
		}
		ws, err := windowstate.Read(windowID)
		if err == nil {
			if ws.SessionID != "" || ws.PendingTool == windowstate.PendingTrust || ws.Launch == windowstate.LaunchFailed {
				return
			}
			if o, ok := launchwatch.ReadOutcome(ws.LaunchLog, ws.LaunchLogOffset); ok && o.Failed() {
				reportLaunchFailure(windowID, pane, o.ErrorLine, o.ExitCode)
				return
			}
			if pane == "" && tmux.IsPaneID(ws.MainPane) {
				pane = ws.MainPane
			}
		}
		if pane == "" {
			pane = lwPaneOf(windowID)
		}
		text, cerr := "", fmt.Errorf("no pane for %s", windowID)
		if tmux.IsPaneID(pane) {
			text, cerr = lwCapture(pane)
		}
		if cerr != nil {
			if fails++; fails >= launchWatchMaxFails {
				logging.Debug("launch-watch: %s: %v, stopping", windowID, cerr)
				return
			}
		} else {
			fails = 0
			if f, dead := panestate.LaunchFailed(text); dead {
				reportLaunchFailure(windowID, pane, paneErrorLine(f), f.ExitCode)
				return
			}
			if harness.For(ws.Harness).Caps().TrustDialog && panestate.IsTrustDialog(text) {
				reportTrustPrompt(windowID, pane, trustFolder(text, ws))
				return
			}
		}
		if !lwNow().Before(deadline) {
			logging.Debug("launch-watch: %s has no session after %s, leaving it pending", windowID, launchWatchFor)
			return
		}
		lwSleep(launchWatchEvery)
	}
}

// paneErrorLine is the error line of a failure read from the pane.
func paneErrorLine(f panestate.LaunchFailure) string {
	if f.ErrorLine != "" {
		return launchwatch.CleanErrorLine(f.ErrorLine)
	}
	return "agent program exited with code " + f.ExitCode
}

// launchFailedNotificationType is the sendAlert type for a launch whose
// agent program exited before its session started.
const launchFailedNotificationType = "launch_failed"

// reportLaunchFailure marks windowID's launch failed: Launch
// windowstate.LaunchFailed with errLine as LaunchError, state idle and an
// "errors" attention whose detail is the error line (the ! glyph, the hub
// row, `status`, the phone), then sends a desktop alert. The mark is made at
// most once, and never on a window whose session started: a healthy launch
// is never marked failed. SessionStart clears it
// (windowstate.MarkSessionStarted).
func reportLaunchFailure(windowID, pane, errLine, exitCode string) {
	marked := false
	var ws windowstate.WindowState
	_, _, err := winname.Transact(windowID, func(w *windowstate.WindowState) {
		if w.SessionID != "" || w.Launch == windowstate.LaunchFailed {
			return
		}
		now := lwNow()
		w.State = "idle"
		w.Launch, w.LaunchError = windowstate.LaunchFailed, errLine
		w.Attention = &windowstate.Attention{Reason: windowstate.AttentionErrors, Detail: "launch failed: " + errLine, At: now}
		marked = true
		ws = *w
	})
	if err != nil {
		logging.Warn("launch-watch: marking %s launch failed: %v", windowID, err)
		return
	}
	if !marked {
		return
	}
	logging.Log("launch-watch: %s launch failed (exit %s): %s; log %s", windowID, exitCode, errLine, ws.LaunchLog)
	agent := ws.AgentName
	target := pane
	if !tmux.IsPaneID(target) {
		target = windowID
	}
	sessionName := lwSession(target)
	title, titled := alertTitle(ws, agent, windowID)
	sendAlert(agent, launchFailedNotificationType, notify.Options{
		Title:    title,
		Subtitle: alertSubtitle("Launch failed", titled, agent, strings.TrimPrefix(sessionName, "agentctl-"), alertHandle(ws)),
		Message:  alertMessage(errLine),
		Env: map[string]string{
			"AGENTCTL_AGENT_NAME":        agent,
			"AGENTCTL_NOTIFICATION_TYPE": launchFailedNotificationType,
			"AGENTCTL_WINDOW_ID":         windowID,
			"AGENTCTL_SESSION_NAME":      sessionName,
			"AGENTCTL_SWITCH_TARGET":     tmuxSwitchTarget(sessionName, windowID),
		},
	})
}

// trustFolder is the folder the dialog names, or the window's own dir when
// the pane cut the path off.
func trustFolder(text string, ws windowstate.WindowState) string {
	if f := panestate.TrustFolder(text); f != "" && !strings.HasSuffix(f, "…") {
		return f
	}
	if ws.WorktreeDir != "" {
		return ws.WorktreeDir
	}
	return ws.WorkDir
}

// reportTrustPrompt marks windowID blocked on the folder-trust dialog
// (PendingTool windowstate.PendingTrust, the folder as its detail, ⏸ in the
// window name), then sends the blocked desktop notification. The mark is
// made at most once: a window whose session already started, or already
// marked, is left alone and nothing is sent. The first hook of the session clears it
// (windowstate.ClearPendingTrust).
func reportTrustPrompt(windowID, pane, folder string) {
	marked := false
	var ws windowstate.WindowState
	_, _, err := winname.Transact(windowID, func(w *windowstate.WindowState) {
		if w.SessionID != "" || w.PendingTool == windowstate.PendingTrust {
			return
		}
		if w.State != "blocked" || w.BlockedSince.IsZero() {
			w.BlockedSince = lwNow()
		}
		w.State = "blocked"
		w.PendingTool, w.PendingToolDetail, w.PendingToolAt = windowstate.PendingTrust, folder, lwNow()
		w.Launch = windowstate.LaunchTrustPrompt
		marked = true
		ws = *w
	})
	if err != nil {
		logging.Warn("launch-watch: marking %s blocked on folder trust: %v", windowID, err)
		return
	}
	if !marked {
		return
	}
	logging.Log("launch-watch: %s is waiting on the folder trust prompt for %s", windowID, folder)
	agent := ws.AgentName
	sessionName := lwSession(pane)
	title, titled := alertTitle(ws, agent, windowID)
	sendAlert(agent, trustNotificationType, notify.Options{
		Title:    title,
		Subtitle: alertSubtitle("Trust this folder?", titled, agent, strings.TrimPrefix(sessionName, "agentctl-"), alertHandle(ws)),
		Message:  alertMessage("Claude Code is asking whether to trust " + folder + ". Answer it in the window."),
		Env: map[string]string{
			"AGENTCTL_AGENT_NAME":        agent,
			"AGENTCTL_NOTIFICATION_TYPE": trustNotificationType,
			"AGENTCTL_WINDOW_ID":         windowID,
			"AGENTCTL_TOOL_NAME":         windowstate.PendingTrust,
			"AGENTCTL_SESSION_NAME":      sessionName,
			"AGENTCTL_SWITCH_TARGET":     tmuxSwitchTarget(sessionName, windowID),
		},
	})
}
