package fleet

import (
	"time"

	"github.com/blsmth/agentctl/internal/nick"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// Meta is the per-window detail that lives in windowstate but never reaches
// state.json: how the window was launched, its dispatch metadata, and the
// spawned-by link back to whatever dispatched it.
//
// state.json is the monitor's rendering-oriented snapshot; windowstate is the
// hook-written record of how the window came to exist. A status query needs
// both, so Meta is loaded alongside a Group's Rows rather than folded into
// state.AgentState (which would mean widening what every monitor tick writes).
type Meta struct {
	WindowID      string
	Mode          string // "dispatch", "adhoc", "bare", "custom"
	Backend       string // config backend name; "" = Anthropic
	Ticket        string
	TicketTitle   string
	Task          string // ad-hoc dispatch task line
	Prompt        string // full initial prompt (windowstate Prompt only)
	FirstPrompt   string // short first prompt (~500 runes), fallback for Prompt
	PromptScanKey string // see windowstate.PromptScanKey
	PromptScanAt  time.Time
	Branch        string
	WorktreeDir   string
	LogPath       string
	// SessionName and RequestedSessionName are the Claude Code session names
	// (windowstate session_name, requested_session_name); verified when the
	// name is known to be the one claude uses.
	SessionName          string
	RequestedSessionName string
	SessionNameVerified  bool
	// Nick is the window's short human name: windowstate nick, else the one
	// a legacy window's session name ends in (nick.Of).
	Nick                 string
	SessionID            string
	SpawnedBy            string // raw windowstate value — see ParentTrusted before showing it
	SpawnedBySession     string
	UpdatedAt            time.Time
	PRNumber             int
	PRURL                string
	// Pane layout (windowstate main_pane, chrome_bar_pane, hud_pane).
	MainPane      string
	ChromeBarPane string
	HudPane       string

	PendingTool       string
	PendingToolDetail string
	BlockedSince      time.Time
	StateSince        time.Time
	CostUSD           float64

	// Account is the configured Claude account; ReviewPR and ReviewRepo name
	// what a review-pr window reviews.
	Account    string
	ReviewPR   int
	ReviewRepo string

	// ScheduledBy is the `agentctl cron` job that launched the window and
	// ScheduledAt when it fired; both empty for every other launch.
	ScheduledBy string
	ScheduledAt time.Time

	// Launch, LaunchError and LaunchLog are the windowstate launch outcome
	// (windowstate.LaunchPending, ...); APIError is the error type of the
	// last API failure that ended a turn (windowstate Error).
	Launch      string
	LaunchError string
	LaunchLog   string
	APIError    string

	// RemoteParent is the controller window that dispatched this one to
	// this machine (windowstate remote_parent); zero for every other launch.
	RemoteParent RemoteParent
}

// LaunchState is the window's launch state: the recorded one, else
// "started" for a window whose session is linked (records from before the
// field existed), else "".
func (m Meta) LaunchState() string {
	if m.Launch != "" {
		return m.Launch
	}
	if m.SessionID != "" {
		return windowstate.LaunchStarted
	}
	return ""
}

// ParentTrusted reports whether SpawnedBy actually identifies the window that
// dispatched this one.
//
// It is only trustworthy for dispatched windows, and SpawnedBySession is the
// discriminator. The reason is in how the two values are produced:
//
//   - A dispatched launch runs with AGENTCTL_SESSION_ID set, so
//     signal.ResolveWindowID resolves the parent via its first and reliable
//     step: session UUID → windowstate lookup. Both fields get written.
//
//   - A bare/menu launch has neither AGENTCTL_SESSION_ID nor TMUX_PANE, so
//     resolution falls through to the last-resort step: the AGENTCTL_WINDOW_ID
//     environment variable. Older builds published it with `tmux
//     set-environment -t <session>` (tmux has no window-scoped environment,
//     so it was session-global and last-writer-wins), and windows they left
//     behind still report the *previously created* window as their parent.
//     Launches now clear that session value instead, but records written
//     before remain. SpawnedBySession stays empty because there was no
//     session UUID to record.
//
// So: non-empty SpawnedBySession means a real dispatcher; empty means the
// SpawnedBy value is an artifact of that env leak and must not be displayed as
// a parent. Callers render "-" rather than a plausible-looking wrong answer.
func (m Meta) ParentTrusted() bool { return m.SpawnedBySession != "" }

// Parent returns the dispatching window ID, or "" when the recorded value is
// not trustworthy. Prefer this over reading SpawnedBy directly.
func (m Meta) Parent() string {
	if !m.ParentTrusted() {
		return ""
	}
	return m.SpawnedBy
}

// Dispatched reports whether this window was launched by another agent, as
// opposed to interactively from the menu or hub.
func (m Meta) Dispatched() bool { return m.Mode != "" && m.Mode != "bare" }

// Detached reports whether this window was dispatched but never recorded a
// dispatcher (phone dispatch, cron): it has no parent by definition. It keys
// off the raw SpawnedBy, not Parent(), which blanks untrusted values.
func (m Meta) Detached() bool { return m.Dispatched() && m.SpawnedBy == "" }

// SnapshotMeta returns all metadata captured with the rows, including IDs
// without rows. Group copies share the map and its contents as read-only.
// Manually constructed local groups without a snapshot read from disk.
func (g Group) SnapshotMeta() map[string]Meta {
	if g.Host != "" {
		return map[string]Meta{}
	}
	if g.meta != nil {
		return g.meta
	}
	return LoadMeta(g)
}

// LoadMeta reads every windowstate record in a group's runtime directory as it
// is now (stat-gated: unchanged files come from the cache), keyed by window ID. Returns an empty (non-nil) map when the group has no
// runtime dir or the directory is unreadable — a group whose windowstate is
// missing still renders from tmux, just without launch metadata. A remote
// group (Host set) has no local records: its map is always empty.
func LoadMeta(g Group) map[string]Meta {
	if g.Host != "" {
		return map[string]Meta{}
	}
	return metaFromRecords(allFromFn(windowstate.WindowsDirFor(g.RuntimeDir)))
}

func metaFromRecords(records map[string]windowstate.WindowState) map[string]Meta {
	out := make(map[string]Meta, len(records))
	for id, ws := range records {
		m := Meta{
			WindowID:             id,
			Mode:                 ws.Mode,
			Backend:              ws.Backend,
			Ticket:               ws.Ticket,
			TicketTitle:          ws.TicketTitle,
			Task:                 ws.Task,
			Prompt:               ws.Prompt,
			FirstPrompt:          ws.FirstPrompt,
			PromptScanKey:        ws.PromptScanKey,
			PromptScanAt:         ws.PromptScanAt,
			Branch:               ws.Branch,
			WorktreeDir:          ws.WorktreeDir,
			LogPath:              ws.LogPath,
			SessionName:          ws.SessionName,
			RequestedSessionName: ws.RequestedSessionName,
			SessionNameVerified:  ws.SessionNameVerified,
			SessionID:            ws.SessionID,
			Nick:                 nick.Of(ws.Nick, ws.SessionName),
			SpawnedBy:            ws.SpawnedBy,
			SpawnedBySession:     ws.SpawnedBySession,
			UpdatedAt:            ws.UpdatedAt,
			PRNumber:             ws.PRNumber,
			PRURL:                ws.PRURL,
			MainPane:             ws.MainPane,
			ChromeBarPane:        ws.ChromeBarPane,
			HudPane:              ws.HudPane,

			PendingTool:       ws.PendingTool,
			PendingToolDetail: ws.PendingToolDetail,
			BlockedSince:      ws.BlockedSince,
			StateSince:        ws.StateSince,
			CostUSD:           ws.CostUSD,
			Account:           ws.Account,
			ScheduledBy:       ws.ScheduledBy,
			ScheduledAt:       ws.ScheduledAt,
			Launch:            ws.Launch,
			LaunchError:       ws.LaunchError,
			LaunchLog:         ws.LaunchLog,
			APIError:          ws.Error,
		}
		if ws.Review != nil {
			m.ReviewPR, m.ReviewRepo = ws.Review.PR, ws.Review.Repo
		}
		if rp := ws.RemoteParent; rp != nil {
			m.RemoteParent = RemoteParent{ControllerID: rp.ControllerID, Window: rp.Window, SessionID: rp.SessionID, Agent: rp.Agent}
		}
		out[id] = m
	}
	return out
}
