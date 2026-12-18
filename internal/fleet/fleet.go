// Package fleet is the data layer for the hub's cross-session aggregator view.
// It is deliberately kept free of any Bubble Tea / terminal dependency so it
// can be exercised with table-driven tests and no TTY: Load (and LoadGroup)
// do the I/O (registry, tmux, windowstate), while tagging, ordering, and
// rollup are pure functions over slices.
package fleet

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/registry"
	"github.com/blsmth/agentctl/internal/state"
	"github.com/blsmth/agentctl/internal/tmux"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// Row is one agent window, tagged with the session and project it belongs
// to. state.AgentState itself carries no session/project key — rows are
// tagged at load time from the registry entry the snapshot came from, so the
// per-project monitors that write state.AgentState stay unchanged.
type Row struct {
	Session string // tmux session name, e.g. "agentctl-myproject"
	Project string // display name for the project (the session's directory basename)
	state.AgentState

	// Dispatched is true when another agent launched this window via
	// `agentctl dispatch`, false for windows launched interactively from the
	// menu or hub (and for windows with no windowstate record).
	Dispatched bool

	// Detached is true for a dispatched window that recorded no dispatcher
	// (launched from the phone or cron). It is a tree root, like a bare session.
	Detached bool

	// Shell marks a plain "shell" window. It is shown in the hub so it can be
	// selected, viewed and closed, but it is not an agent: no state, no
	// windowstate record, and it never feeds the group rollup.
	Shell bool

	// Parent is the tmux window ID (same session) of the agent that
	// dispatched this window, or "" when none or untrusted (see
	// Meta.Parent).
	Parent string

	// StateSince is when the window entered its current state (BlockedSince
	// for a blocked row); zero when unknown. Set by TagMeta.
	StateSince time.Time

	// PendingTool and PendingToolDetail name the tool a blocked window's
	// dialog asks about and what it is asked to do. Set by TagMeta only
	// while the row is blocked: hook-pre-tool records PendingTool on every
	// tool call, so it means nothing otherwise.
	PendingTool       string
	PendingToolDetail string

	// Recap is the row's "what is it working on" line, and PRNumber/PRURL the
	// PR link: windowstate's pair (TagMeta), else the newest log record (TagLogs).
	Recap    RecapLine
	PRNumber int
	PRURL    string

	// WaitingOn lists the working or blocked child windows an otherwise idle
	// orchestrator is waiting on. Set by TagWaiting; display only.
	WaitingOn []WaitChild

	// Host is the paired remote host the row runs on ("" = this machine), and
	// Remote the window as the host rendered it (RowFromWindow); both unset
	// for local rows. A remote row's WindowID and Session name the host's
	// tmux, never a local window.
	Host   string
	Remote *Window
	// Stale marks a remote row of a host whose rows are last known (not live);
	// display only: the age and state read as "?".
	Stale bool
}

// RollupStatus is a rolled-up status across a set of rows, in the group-level
// attention-priority order used for group headers:
// Blocked > Working > Done > Idle. It does not affect ordering.
type RollupStatus int

const (
	RollupBlocked RollupStatus = iota
	RollupWorking
	RollupDone
	RollupIdle
)

// String returns the lowercase name of the rollup status.
func (r RollupStatus) String() string {
	switch r {
	case RollupBlocked:
		return "blocked"
	case RollupWorking:
		return "working"
	case RollupDone:
		return "done"
	case RollupIdle:
		return "idle"
	}
	return "unknown"
}

// Group is one session's worth of agents: the session name, a display name
// for its project, the rolled-up status across all its rows, and the rows
// themselves (already ordered). Rows are built from `tmux list-windows` plus
// windowstate (see LoadAgents), never from state.json, so a group is as live
// as tmux and the hooks are; when tmux cannot list the session the group has
// no rows.
type Group struct {
	meta map[string]Meta

	Session string
	Project string
	Rollup  RollupStatus
	Rows    []Row

	// RuntimeDir is the session's .agentctl directory — where its windows/
	// records live. Carried through so a caller can reach that session's
	// windowstate records (see LoadMeta).
	RuntimeDir string

	// ProjectDir is the session's project directory (tmux #{session_path},
	// or the registry's ProjectDir). Used as the cwd when launching a new
	// agent into this session from the hub.
	ProjectDir string

	// Host is the paired remote host the group runs on ("" = this machine).
	// A remote group has no RuntimeDir, and its ProjectDir is a path on the
	// host: nothing local may act on it (see hosts.RemoteGroups).
	Host string
	// HostState is set on a remote group whose rows are the last known ones:
	// the host is unreachable, revoked, or its cache went stale. Nil while
	// the host is live.
	HostState *HostState
}

// HostState is why a remote group's rows may be out of date.
type HostState struct {
	// Connected is false when the laptop lost the host (or never reached it).
	Connected bool
	// Since is when the rows were last known good: the disconnect time, or
	// the last update of a stale cache. Zero when never reached.
	Since time.Time
	// Error says what went wrong ("" for a cache that merely went stale).
	Error string
	// Revoked marks a host that refused the controller credential (401/403).
	Revoked bool
}

// Live reports whether the group's rows are current: a local group, or a
// remote one with no HostState.
func (g Group) Live() bool { return g.HostState == nil }

// Load discovers every live agentctl session — primarily via tmux's
// #{session_path} (ListSessionsWithPaths), enriched by the registry — and
// builds one Group per surviving entry. It never aborts on a single
// session's problem: a session tmux cannot list renders as an empty group
// rather than failing the caller's whole aggregation. See docs/fleet-view-design.md for why tmux,
// not the registry, is the primary discovery source.
func Load() ([]Group, error) { return load(false) }

// LoadWithShells includes neutral shell rows for the hub and serve.
// Shells never contribute to the rollup.
func LoadWithShells() ([]Group, error) { return load(true) }

// listAllFn lists the live tmux sessions and their windows in one tmux
// call; a var so tests can fail it.
var listAllFn = tmux.ListAllErr

func load(shells bool) ([]Group, error) {
	listing, lerr := listAllFn()
	sessions, entries, err := liveEntries(listing.Sessions, lerr)
	if err != nil {
		return nil, err
	}
	// A session the listing lacks (or any session when it failed) cannot be
	// listed: its group is empty, as when a per-session call failed.
	listWindows := func(session string) ([]tmux.WindowInfo, error) {
		if lerr != nil {
			return nil, lerr
		}
		wins, ok := listing.Windows[session]
		if !ok {
			return nil, fmt.Errorf("tmux session %q not listed", session)
		}
		return wins, nil
	}

	merged := MergeSessions(sessions, entries)

	groups := make([]Group, 0, len(merged))
	for _, e := range merged {
		groups = append(groups, loadGroupWith(e, shells, listWindows))
	}
	return OrderGroupsBy(groups, LoadGroupOrder()), nil
}

// liveEntries lists the tmux sessions and the registry, deregistering entries
// whose session tmux no longer reports. When the listing fails the registry
// is read but not pruned: a transient tmux error is not "every session is
// gone", and registration is register-once, so a wrongful prune would hide
// other projects from hook handle lookups until they next register.
func liveEntries(sessions []tmux.SessionInfo, lerr error) ([]tmux.SessionInfo, []registry.Entry, error) {
	if lerr != nil {
		logging.Log("fleet: %v; registry not pruned", lerr)
		entries, err := registry.List()
		if err != nil {
			return nil, nil, fmt.Errorf("reading registry: %w", err)
		}
		return nil, entries, nil
	}
	live := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		live[s.Name] = true
	}
	entries, err := registry.Prune(live)
	if err != nil {
		return nil, nil, fmt.Errorf("pruning registry: %w", err)
	}
	return sessions, entries, nil
}

// MergeSessions combines tmux's live agentctl-* sessions — the primary
// discovery source, keyed by session name, with the project directory read
// directly from tmux's #{session_path} — with the registry, which is
// enrichment plus the Phase 3 remote seam.
//
// Every agentctl-* session tmux reports (other than the hub session, which
// owns no agents and whose .agentctl/ is a scratch dir) is included, even if
// it never registered — this is what makes discovery independent of monitor
// version or registry state. A registry entry for that same session name
// enriches the result: its RuntimeDir wins over the tmux-derived
// "<path>/.agentctl" (a session's cwd can differ from its project root),
// along with PID/StartedAt/Host/ProjectDir.
//
// A registry entry with no matching tmux session is stale for a local entry
// (dropped here — registry.Prune, already run by the caller, will clean up
// the file itself) but kept for a non-local (remote) entry, which is the
// Phase 3 seam: a remote host's sessions have no local tmux session to match
// against.
//
// Pure function — no I/O — so it's directly table-driven testable.
func MergeSessions(sessions []tmux.SessionInfo, entries []registry.Entry) []registry.Entry {
	byName := make(map[string]registry.Entry, len(entries))
	for _, e := range entries {
		byName[e.SessionName] = e
	}

	seen := make(map[string]bool, len(sessions))
	out := make([]registry.Entry, 0, len(sessions)+len(entries))

	for _, s := range sessions {
		if !isAgentctlSessionName(s.Name) || s.Name == tmux.HubSessionName || tmux.IsAnyViewerSession(s.Name) {
			continue
		}
		if seen[s.Name] {
			continue // session names are unique in tmux; defensive dedupe
		}
		seen[s.Name] = true

		e := registry.Entry{
			SessionName: s.Name,
			ProjectDir:  s.Path,
			RuntimeDir:  filepath.Join(s.Path, ".agentctl"),
			Host:        "local",
		}
		if reg, ok := byName[s.Name]; ok {
			// Registry enrichment: authoritative RuntimeDir plus diagnostics.
			e.RuntimeDir = reg.RuntimeDir
			e.PID = reg.PID
			e.StartedAt = reg.StartedAt
			if reg.Host != "" {
				e.Host = reg.Host
			}
			if reg.ProjectDir != "" {
				e.ProjectDir = reg.ProjectDir
			}
		}
		out = append(out, e)
	}

	for _, e := range entries {
		if seen[e.SessionName] {
			continue
		}
		if e.Host != "" && e.Host != "local" {
			out = append(out, e) // remote seam: no local tmux session to match
		}
		// Local entry with no live tmux session is stale — drop it; the
		// registry's own Prune (already run by the caller) removes the file.
	}

	return out
}

// isAgentctlSessionName reports whether a tmux session name is one the hub
// discovers agents from: the "agentctl-<dir>" pattern used by every
// per-project session.
func isAgentctlSessionName(name string) bool {
	return strings.HasPrefix(name, "agentctl-")
}

// LoadGroup builds a single Group from one registry entry: tmux's window
// list for the session joined with its windowstate records (LoadAgents).
// Never returns an error — if tmux cannot list the session (server gone) the
// group is empty. state.json is not consulted beyond optional token
// enrichment.
func LoadGroup(e registry.Entry) Group { return loadGroup(e, false) }

func loadGroup(e registry.Entry, withShells bool) Group {
	return loadGroupWith(e, withShells, listWindowsFn)
}

func loadGroupWith(e registry.Entry, withShells bool, listWindows func(string) ([]tmux.WindowInfo, error)) Group {
	project := projectDisplayName(e)
	g := Group{
		Session:    e.SessionName,
		Project:    project,
		Rollup:     RollupIdle,
		RuntimeDir: e.RuntimeDir,
		ProjectDir: e.ProjectDir,
	}
	view, err := readSessionWith(e.SessionName, e.RuntimeDir, listWindows)
	if err != nil {
		g.meta = map[string]Meta{}
		return g
	}
	g.meta = metaFromRecords(view.records)
	rows := TagAgents(e.SessionName, project, view.agents)
	TagMeta(rows, g.meta)
	TagLogs(rows)
	g.Rollup = RollupRows(rows)
	if withShells {
		for _, s := range ShellWindows(view.wins) {
			rows = append(rows, Row{Session: e.SessionName, Project: project, AgentState: s, Shell: true})
		}
		rows = SortRows(rows)
	}
	g.Rows = rows
	return g
}

// projectDisplayName derives a human-friendly project name from a registry
// entry, falling back to the session name when the project directory is
// empty or a bare path component.
func projectDisplayName(e registry.Entry) string {
	name := filepath.Base(e.ProjectDir)
	if name == "" || name == "." || name == "/" {
		return e.SessionName
	}
	return name
}

// TagAgents tags already-built agent views with the session and project and
// orders them by window index.
func TagAgents(session, project string, agents []state.AgentState) []Row {
	rows := make([]Row, 0, len(agents))
	for _, a := range agents {
		rows = append(rows, Row{Session: session, Project: project, AgentState: a})
	}
	return SortRows(rows)
}

// IsNonAgentWindow reports whether a window name is the persistent "shell"
// window, which is never an agent and which commands (e.g. `agentctl sweep`)
// must never touch. Improve windows ("improve~*") are agents: they show in the
// hub and sweep may close an idle one (see cleanup.ClassifyWindow).
func IsNonAgentWindow(name string) bool {
	return name == "shell"
}

// SortRows orders rows within a group by WindowIndex (tmux's window order)
// only. State deliberately plays no part, so agents do not jump around as
// their state changes. Returns a new slice; the input is left untouched.
func SortRows(rows []Row) []Row {
	sorted := make([]Row, len(rows))
	copy(sorted, rows)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].WindowIndex < sorted[j].WindowIndex
	})
	return sorted
}

// SortRowsRecent orders rows within a group by most recent activity first
// (LastActivity). Rows with no recorded activity sort last, and ties fall
// back to WindowIndex so the order is stable. State plays no part. Returns a
// new slice; the input is left untouched.
func SortRowsRecent(rows []Row) []Row {
	sorted := make([]Row, len(rows))
	copy(sorted, rows)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.LastActivity != b.LastActivity {
			return a.LastActivity > b.LastActivity
		}
		return a.WindowIndex < b.WindowIndex
	})
	return sorted
}

// rollupOf returns the group-level RollupStatus contribution of a single
// row: blocked if State is "blocked", else working if State is "working",
// else done if Done is true (unseen completion), else idle.
func rollupOf(r Row) RollupStatus {
	switch {
	case r.State == "blocked":
		return RollupBlocked
	case r.State == "working":
		return RollupWorking
	case r.Done:
		return RollupDone
	default:
		return RollupIdle
	}
}

// RollupRows computes the rolled-up status across a set of rows: blocked if
// any row is blocked, else working if any is working, else done if any is
// done (unseen), else idle. An empty slice rolls up to idle.
func RollupRows(rows []Row) RollupStatus {
	best := RollupIdle
	for _, r := range rows {
		if ro := rollupOf(r); ro < best {
			best = ro
			if best == RollupBlocked {
				break // can't get more urgent than blocked
			}
		}
	}
	return best
}

// OrderGroups sorts groups alphabetically by project display name
// (case-insensitive), breaking ties by session name. Rollup status plays no
// part, so groups stay put as their agents change state. This is the default
// order; Load applies the user's saved order on top of it (OrderGroupsBy).
// Returns a new slice; the input is left untouched.
func OrderGroups(groups []Group) []Group {
	sorted := make([]Group, len(groups))
	copy(sorted, groups)
	sort.SliceStable(sorted, func(i, j int) bool {
		pi, pj := strings.ToLower(sorted[i].Project), strings.ToLower(sorted[j].Project)
		if pi != pj {
			return pi < pj
		}
		return sorted[i].Session < sorted[j].Session
	})
	return sorted
}

// FirstBlocked returns the first blocked agent across all groups, walking
// groups then rows in the exact order Load produces (groups in the user's
// saved order, new ones alphabetical after them; rows by window index within
// each group) — so the hub view and the
// `jump-next-blocked` command always agree on which agent is "next".
// Returns nil if no agent is blocked anywhere.
func FirstBlocked(groups []Group) *Row {
	for i := range groups {
		if groups[i].Host != "" {
			continue // a remote window is not a local jump target
		}
		for j := range groups[i].Rows {
			if groups[i].Rows[j].State == "blocked" {
				return &groups[i].Rows[j]
			}
		}
	}
	return nil
}

// ActivityLine returns a short "what's this agent doing" summary: the last
// tool detail (e.g. "Editing monitor.go"), falling back to the last
// assistant text block when no tool activity is recorded. Callers are
// responsible for truncating to the available render width.
//
// The result is defensively flattened to a single line even though
// logstream already flattens LastToolDetail/LastText at the source: this
// view also reads state.json snapshots written by other projects' monitor
// binaries (see MergeSessions) and by older monitors already on disk before
// the source-side flatten shipped, so it cannot assume clean input.
func ActivityLine(r Row) string {
	if r.State == "blocked" && r.PendingTool == windowstate.PendingTrust {
		return TrustActivity(r.PendingToolDetail)
	}
	if r.LastToolDetail != "" {
		return flattenWhitespace(r.LastToolDetail)
	}
	return flattenWhitespace(r.LastText)
}

// PendingLabel is the readable name of a blocked row's PendingTool, for the
// "needs you" line and push text: a tool name is shown as is, agentctl's own
// markers get words.
func PendingLabel(tool string) string {
	if tool == windowstate.PendingTrust {
		return "folder trust"
	}
	return tool
}

// TrustActivity is the activity line of a window stopped on the folder-trust
// dialog (see windowstate.PendingTrust); folder is the path it asks about.
func TrustActivity(folder string) string {
	if folder = flattenWhitespace(folder); folder != "" {
		return "waiting on folder trust: " + folder
	}
	return "waiting on folder trust"
}

// flattenWhitespace collapses any run of whitespace into a single space and
// trims the ends. See logstream.flattenWhitespace for the source-side
// equivalent this mirrors defensively.
func flattenWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
