package demo

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/tmux"
)

// A scene's view: step points the hub's live viewer at a window, the way a
// click on the window's tab in the viewer's chrome bar does: the viewer
// switches and the hub list follows its selection. The tape runs it as
// `<seeder> view` from tmux's command prompt, hidden, so the recording
// cuts straight to the new window.

// viewWait bounds how long view waits for a worker's window to start.
const viewWait = 15 * time.Second

// viewPoll is how often view checks for the worker's window.
const viewPoll = 200 * time.Millisecond

// viewTarget is where a view: key points: a scene window from the
// manifest, else the window a worker script's dispatch opened.
func viewTarget(l Layout, m *Manifest, key string, wait time.Duration) (string, error) {
	if p, ok := m.Windows[key]; ok {
		return p.ID, nil
	}
	deadline := time.Now().Add(wait)
	for {
		if s, ok := readStarted(l.Storyboard(), key); ok {
			return s.WindowID, nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("worker %q has not started a window", key)
		}
		time.Sleep(viewPoll)
	}
}

// RunView points the live viewer at key's window. It must run in a process
// whose environment Layout.Isolate has replaced (tmux talks to the demo
// server). A failure is also shown as a tmux message, since the tape runs
// it with no visible output.
func RunView(l Layout, key string) error {
	err := runView(l, key)
	if err != nil {
		tmux.DisplayMessage("demo view: " + err.Error())
	}
	return err
}

func runView(l Layout, key string) error {
	m, err := LoadManifest(l)
	if err != nil {
		return err
	}
	id, err := viewTarget(l, m, key, viewWait)
	if err != nil {
		return err
	}
	st := tmux.HubViewerState()
	if st.Viewer == "" {
		return fmt.Errorf("no hub live viewer is open (open the hub and select a row first)")
	}
	// The viewer is grouped with its home session: it can show only that
	// session's windows.
	ids, err := Tmux{Layout: l}.Run("list-windows", "-t", tmux.ExactSession(st.Home), "-F", "#{window_id}")
	if err != nil {
		return err
	}
	if !slices.Contains(strings.Fields(ids), id) {
		return fmt.Errorf("window %s is not in %s, the session the viewer shows; view: switches within it", id, st.Home)
	}
	return tmux.SelectViewerWindow(st.Viewer, id)
}
