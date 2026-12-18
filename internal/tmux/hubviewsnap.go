package tmux

import "strings"

// viewerSessionsFormat reads, per session, everything the hub's viewer poll
// needs: name, group, the active window id and the tab-click intent.
const viewerSessionsFormat = "#{session_name}\t#{session_group}\t#{window_id}\t#{" + viewerIntentOption + "}"

// viewerClientsFormat names the session each client is attached to.
const viewerClientsFormat = "#{client_session}"

type viewerSessionRow struct{ name, group, window, intent string }

func parseViewerSessionRows(out string) []viewerSessionRow {
	var rows []viewerSessionRow
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.SplitN(line, "\t", 4)
		if f[0] == "" {
			continue
		}
		r := viewerSessionRow{name: f[0]}
		if len(f) > 1 {
			r.group = f[1]
		}
		if len(f) > 2 {
			r.window = f[2]
		}
		if len(f) > 3 {
			r.intent = f[3]
		}
		rows = append(rows, r)
	}
	return rows
}

// snapshotViewerState derives the viewer state from one list-sessions and one
// list-clients read. It mirrors currentViewer/homeOfViewer/hubViewed: the
// viewer is the first viewer session with an attached client (else the first
// viewer session); Viewed is its active window unless it has no client or its
// home session has a direct client of its own.
func snapshotViewerState(sessionsOut, clientsOut string) ViewerState {
	rows := parseViewerSessionRows(sessionsOut)
	attached := map[string]bool{}
	for c := range strings.SplitSeq(clientsOut, "\n") {
		if c = strings.TrimSpace(c); c != "" {
			attached[c] = true
		}
	}
	var viewer *viewerSessionRow
	hasClient := false
	for i := range rows {
		if !IsViewerSession(rows[i].name) {
			continue
		}
		if attached[rows[i].name] {
			viewer, hasClient = &rows[i], true
			break
		}
		if viewer == nil {
			viewer = &rows[i]
		}
	}
	if viewer == nil {
		return ViewerState{}
	}
	var members []string
	if viewer.group != "" {
		for _, r := range rows {
			if r.group == viewer.group {
				members = append(members, r.name)
			}
		}
	}
	home := pickHomeSession(members)
	_, intent, token := parseViewerState(viewer.window + " " + viewer.intent)
	st := ViewerState{Viewer: viewer.name, Home: home, Window: viewer.window, Intent: intent, IntentToken: token}
	if hasClient && viewer.window != "" && !(home != "" && attached[home]) {
		st.Viewed = viewer.window
	}
	return st
}

// HubViewerSnapshot reads the viewer state with two tmux calls
// (list-sessions, list-clients). Viewed is the window the hub's live pane
// shows to a human (see hubViewed), for handing to SyncHubZoomViewed.
func HubViewerSnapshot() ViewerState {
	sessions, err := hubSnapRun("list-sessions", "-F", viewerSessionsFormat)
	if err != nil {
		return ViewerState{}
	}
	clients, _ := hubSnapRun("list-clients", "-F", viewerClientsFormat)
	return snapshotViewerState(sessions, clients)
}

// hubSnapRun is the tmux runner of HubViewerSnapshot, replaced in tests.
var hubSnapRun = tmuxRun
