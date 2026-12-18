// Package fleetwatch is the fleet event bus behind `agentctl serve`: it
// watches every live session's windowstate directory, rebuilds the fleet
// through fleet (tmux + windowstate, never the monitor), diffs the rendered
// windows and fans typed events out to subscribers (SSE handlers, keep-awake,
// later push).
package fleetwatch

import (
	"time"

	"github.com/blsmth/agentctl/internal/closedlog"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/tmux"
)

// Group is one session's worth of windows as served by /v1/fleet.
type Group struct {
	Session string `json:"session"`
	// Key is the group's fleet.GroupKey, the identity of the saved order.
	Key     string         `json:"key"`
	Project string         `json:"project"`
	Dir     string         `json:"dir"`
	Rollup  string         `json:"rollup"`
	Windows []fleet.Window `json:"windows"`
	// Shells are the session's plain "shell" windows. They are not agents and
	// stay out of Windows, so nothing that walks windows (counts, rollup,
	// diffing, push, sweep) sees them. Always present, [] when none.
	Shells []Shell `json:"shells"`
	// Host is the paired remote host the group runs on, set only on the
	// groups the laptop's serve merges for its phone; omitted for this
	// machine's groups. HostState is set when that host's rows are the last
	// known ones.
	Host      string     `json:"host,omitempty"`
	HostState *HostState `json:"host_state,omitempty"`

	// RuntimeDir is the session's .agentctl dir, watched by the bus.
	RuntimeDir string `json:"-"`
	// Rows and Meta carry the detail the window endpoint renders.
	Rows []fleet.Row           `json:"-"`
	Meta map[string]fleet.Meta `json:"-"`
}

// HostState is why a remote group's rows may be out of date (the JSON of
// fleet.HostState).
type HostState struct {
	// Connected is false when the laptop lost the host (or never reached it).
	Connected bool `json:"connected"`
	// Since (RFC 3339) is when the rows were last known good; omitted when
	// never reached.
	Since string `json:"since,omitempty"`
	// Error says what went wrong.
	Error string `json:"error,omitempty"`
	// Revoked marks a host that refused this machine's credential.
	Revoked bool `json:"revoked,omitempty"`
}

// Shell is one plain shell window of a session.
type Shell struct {
	WindowID string `json:"window_id"`
	Index    int    `json:"index"`
	// Dir is the window's working directory.
	Dir string `json:"dir"`
}

// Source produces the current fleet.
type Source interface {
	Fleet() ([]Group, error)
}

// LiveSource is the production Source: fleet.LoadWithShells over tmux and
// windowstate.
type LiveSource struct{}

// Fleet implements Source.
func (LiveSource) Fleet() ([]Group, error) {
	groups, err := fleet.LoadWithShells()
	if err != nil {
		return nil, err
	}
	return FromFleet(groups), nil
}

// FromFleet converts fleet groups with the metadata captured alongside their rows.
func FromFleet(groups []fleet.Group) []Group {
	out := make([]Group, 0, len(groups))
	known := knownIDs(groups, closedSessions())
	for _, g := range groups {
		meta := g.SnapshotMeta()
		agents := g
		agents.Rows = nil
		shells := []Shell{}
		for _, r := range g.Rows {
			if !r.Shell {
				agents.Rows = append(agents.Rows, r)
			} else if g.Session != tmux.HubSessionName {
				shells = append(shells, Shell{WindowID: r.WindowID, Index: r.WindowIndex, Dir: r.WorkDir})
			}
		}
		g = agents
		wins := g.Windows(meta)
		labelWindows(known, g.Rows, wins)
		out = append(out, Group{
			Session:    g.Session,
			Key:        fleet.GroupKey(g),
			Project:    g.Project,
			Dir:        g.ProjectDir,
			Rollup:     g.Rollup.String(),
			Windows:    wins,
			Shells:     shells,
			RuntimeDir: g.RuntimeDir,
			Rows:       g.Rows,
			Meta:       meta,
		})
	}
	return out
}

// knownIDs is the collision domain of handles: every live session ID and every
// closed one, empty and shell IDs excluded, as fleet.NewIndex collects them.
// Handles computed with fleet.Handle against it equal Index.HandleFor, without
// NewIndex's per-record rows, labels and sort (the closed ledger is ~1k
// records, and Index construction was a third of each refresh).
func knownIDs(groups []fleet.Group, closed []closedlog.Record) []string {
	n := len(closed)
	for _, g := range groups {
		n += len(g.Rows)
	}
	ids := make([]string, 0, n)
	for _, g := range groups {
		for _, r := range g.Rows {
			if r.SessionID != "" && !r.Shell {
				ids = append(ids, r.SessionID)
			}
		}
	}
	for i := range closed {
		if closed[i].SessionID != "" {
			ids = append(ids, closed[i].SessionID)
		}
	}
	return ids
}

// closedSessions is the closed ledger the handle index is built from (a seam
// for tests; reads are cached while the ledger files are unchanged).
var closedSessions = func() []closedlog.Record {
	recs, _ := closedCache.Load(time.Now().Add(-closedlog.MaxAge))
	return recs
}

var closedCache closedlog.Cache

// Closed returns the ledger records closed at or after since, newest first,
// from the same cache the handle index reads (re-read only when the ledger
// files change).
func Closed(since time.Time) ([]closedlog.Record, error) {
	return closedCache.Load(since)
}

// labelWindows sets the person-facing Label (unique within the group) and
// Handle of each window; rows and wins are aligned.
func labelWindows(known []string, rows []fleet.Row, wins []fleet.Window) {
	labels := make([]string, len(rows))
	for i, r := range rows {
		labels[i] = fleet.Label(r, fleet.Scope{})
	}
	labels = fleet.UniqueLabels(labels)
	for i := range rows {
		if i >= len(wins) {
			break
		}
		wins[i].Label = labels[i]
		wins[i].Handle = fleet.Handle(rows[i].SessionID, known)
	}
}

// Find returns the group, row-aligned window and meta for a window ID.
func Find(groups []Group, session, windowID string) (Group, int, bool) {
	for _, g := range groups {
		if g.Session != session {
			continue
		}
		for i, w := range g.Windows {
			if w.WindowID == windowID {
				return g, i, true
			}
		}
	}
	return Group{}, 0, false
}

// Status names the attention state of a window: blocked, working, done or
// idle (the same precedence as fleet's rollup).
func Status(w fleet.Window) string {
	switch {
	case w.State == "blocked":
		return "blocked"
	case w.State == "working":
		return "working"
	case w.Done:
		return "done"
	default:
		return "idle"
	}
}

// Active reports whether any of this machine's windows is working or
// blocked. A remote host's windows (Host set) never keep this machine awake.
func Active(groups []Group) bool {
	for _, g := range groups {
		for _, w := range g.Windows {
			if w.Host != "" {
				continue
			}
			if s := Status(w); s == "blocked" || s == "working" {
				return true
			}
		}
	}
	return false
}
