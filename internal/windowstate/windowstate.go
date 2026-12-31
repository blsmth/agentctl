// Package windowstate provides read/write helpers for per-window JSON state files.
//
// Hooks write directly to these files instead of setting tmux window options,
// eliminating the "hooks → tmux options → monitor → state.json" chain and the
// stale-cache bug that came with it.
//
// File layout:
//
//	.agentctl/windows/<windowID>.json      (state)
//	.agentctl/windows/<windowID>.json.lock (advisory flock)
//
// All writes are atomic (tmp+rename). Concurrent writers use flock on the
// .lock file so partial or interleaved writes cannot occur.
package windowstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/paths"
	"github.com/blsmth/agentctl/internal/safefs"
	"github.com/blsmth/agentctl/internal/transcript"
)

// PendingTrust is the PendingTool of a window stopped on the harness's
// folder-trust dialog, which shows before any hook loads; PendingToolDetail
// holds the folder. Written by the launch watcher (hooks.LaunchWatch, spawned
// by internal/launchwatch) and cleared by the first hook that runs in the
// session (SessionStart, or UserPromptSubmit setting working).
const PendingTrust = "trust"

// Launch states (WindowState.Launch): how far the agent program got.
const (
	// LaunchPending: tmux.LaunchAgent created the window and no session has
	// started yet. A slow start stays pending; it is never turned into
	// failed without an explicit failure signal.
	LaunchPending = "pending"
	// LaunchStarted: SessionStart ran.
	LaunchStarted = "started"
	// LaunchTrustPrompt: the launch watcher saw the folder-trust dialog.
	LaunchTrustPrompt = "trust-prompt"
	// LaunchFailed: the agent program exited non-zero before its session
	// started (the launch script's exit-code line, or its "Launch failed"
	// screen). LaunchError holds the first error line.
	LaunchFailed = "failed"
)

// MarkSessionStarted records that the window's session started: Launch
// becomes LaunchStarted, and a launch failure recorded before (a retry in
// the same window, or a false read) is cleared with the "errors" attention
// it raised. It reports whether a launch-failure attention was cleared.
func MarkSessionStarted(w *WindowState) bool {
	wasFailed := w.Launch == LaunchFailed
	w.Launch = LaunchStarted
	w.LaunchError = ""
	if wasFailed && w.Attention != nil && w.Attention.Reason == AttentionErrors {
		ClearAttention(w)
		return true
	}
	return false
}

// WindowState is the per-window authoritative state written by hooks and read
// by the monitor. It replaces tmux window options as the IPC mechanism.
type WindowState struct {
	State        string `json:"state"`
	LogPath      string `json:"log_path"`
	SessionID    string `json:"session_id"`
	Done         bool   `json:"done"`
	LastToolTime int64  `json:"last_tool_time,omitempty"`
	Ticket       string `json:"ticket,omitempty"`
	TicketTitle  string `json:"ticket_title,omitempty"`
	// Task is a short one-line summary of an ad-hoc (--prompt/--prompt-key)
	// dispatch's prompt, recorded at dispatch time (ticket dispatches have
	// TicketTitle instead). The hub shows it until a recap exists.
	Task string `json:"task,omitempty"`
	// FirstPrompt is the window's first real user prompt (trimmed to ~500
	// runes), written once by hook-title on a window that has neither Task nor
	// TicketTitle. It is a short-title input only; it never drives the recap
	// row, which is what Task is for.
	FirstPrompt string `json:"first_prompt,omitempty"`
	// Prompt is the full initial prompt of an ad-hoc or review dispatch, capped
	// at MaxPromptBytes at launch. The phone's window detail shows it when the
	// task line is tapped; ticket dispatches leave it empty (TicketTitle only).
	Prompt string `json:"prompt,omitempty"`
	// PromptScanKey and PromptScanAt record a transcript scan for Prompt that
	// found nothing (key = session ID + log path), so the phone detail route
	// does not re-read the log on every poll.
	PromptScanKey string    `json:"prompt_scan_key,omitempty"`
	PromptScanAt  time.Time `json:"prompt_scan_at,omitempty"`
	Mode          string    `json:"mode,omitempty"`
	// ImproveRun is the improve run ID of a Mode "improve" window
	// (internal/improverun); the end snapshot and summary key off it.
	ImproveRun string `json:"improve_run,omitempty"`
	// Backend is the name of the config backend this window's claude was
	// launched against ("" = Anthropic). Restore re-resolves it from config.
	Backend string `json:"backend,omitempty"`
	// Account is the configured Claude account (CLAUDE_CONFIG_DIR) the window
	// was launched under ("" = no accounts configured, or an unnamed default
	// dir). Restore relaunches under the same account.
	Account string `json:"account,omitempty"`
	// Harness is the agent program running in the window ("" = claude, the
	// default; see internal/harness). Restore relaunches with the same one.
	Harness string `json:"harness,omitempty"`
	// SessionName is the name passed to claude via -n at launch. Restore and
	// resume reuse it so a relaunched session keeps its cross-session identity.
	// When the statusline push reports a different name (Claude Code
	// deduplicated it, or the user ran /rename), SessionName is overwritten
	// with that effective name and the launch-time name moves to
	// RequestedSessionName.
	SessionName          string `json:"session_name,omitempty"`
	RequestedSessionName string `json:"requested_session_name,omitempty"`
	// SessionNameVerified is true when SessionName is known to be the name
	// claude actually uses: confirmed by a statusline push, or chosen unique
	// per window at dispatch. Only then is the name shown to other agents.
	SessionNameVerified bool `json:"session_name_verified,omitempty"`
	// Nick is the window's short human name ("proud-raven", internal/nick),
	// picked at launch unique among the live windows on the machine and
	// written once by tmux.LaunchAgent. Nothing renames it: /rename, a
	// deduplicated session name, compaction and /clear leave it alone.
	// Empty on windows launched before nicks were stored (nick.Of derives
	// one from SessionName for display). A human handle, never identity.
	Nick          string `json:"nick,omitempty"`
	SubagentCount int    `json:"subagent_count,omitempty"`
	// ActiveSubagents holds running subagents keyed on agent_id (value = start
	// time). SubagentCount mirrors its length. Read it through
	// ActiveSubagentCount, which ignores stale entries.
	ActiveSubagents map[string]time.Time `json:"active_subagents,omitempty"`

	// Branch and WorktreeDir record the dispatch worktree linkage: which git
	// branch this window is working on, and (only when a worktree was
	// actually created for it, never when dispatch fell back to the shared
	// repo dir) the absolute path to that worktree. Populated once at
	// dispatch time (internal/dispatch.Launch); nothing else writes them.
	// This is what lets `agentctl cleanup` map a finished window back to the
	// worktree it left behind.
	Branch      string `json:"branch,omitempty"`
	WorktreeDir string `json:"worktree_dir,omitempty"`
	// Error is the error type of the last API failure that ended a turn
	// (StopFailure: "rate_limit", "server_error", ...). LastError is the
	// last failed tool call ("Bash: exit 1").
	Error     string    `json:"error,omitempty"`
	LastError string    `json:"last_error,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`

	// Launch is how far the agent program got (LaunchPending,
	// LaunchStarted, LaunchTrustPrompt, LaunchFailed); empty on records from
	// before it existed. LaunchError is the first error line of a failed
	// launch. LaunchLog is the launch diagnostics log (shared by every
	// launch of the window name, for humans); LaunchOutput is this launch's
	// own output file (stderr and the exit-code line), which the launch
	// watcher and `dispatch --wait` read. Written by tmux.LaunchAgent, the
	// launch watcher and SessionStart.
	Launch       string `json:"launch,omitempty"`
	LaunchError  string `json:"launch_error,omitempty"`
	LaunchLog    string `json:"launch_log,omitempty"`
	LaunchOutput string `json:"launch_output,omitempty"`

	// SpawnedBy and SpawnedBySession record the dispatcher's reply-to address:
	// the tmux window ID and session UUID of the process that dispatched this
	// agent. Both are the window ID/session pair, not just the window ID,
	// because tmux reuses "@N" window IDs after a window closes -- a bare
	// window ID can silently resolve to an unrelated later agent. They may
	// legitimately be empty when a window has no dispatching parent.
	SpawnedBy        string `json:"spawned_by,omitempty"`         // tmux window ID of the dispatcher
	SpawnedBySession string `json:"spawned_by_session,omitempty"` // dispatcher session UUID

	// ScheduledBy names the `agentctl cron` job that launched this window,
	// and ScheduledAt when it was launched. cron tick uses them for overlap,
	// max_concurrent and timeout decisions. Empty for every other launch.
	ScheduledBy string    `json:"scheduled_by,omitempty"`
	ScheduledAt time.Time `json:"scheduled_at,omitzero"`
	// ScheduledRunEnded is set, and never cleared, once a scheduled window's
	// first run finished a turn (ClaimComplete). Done is cleared by the next
	// prompt, so a human reply would otherwise look like a run still going;
	// cron timeouts cover only the unattended run and skip these windows.
	ScheduledRunEnded bool `json:"scheduled_run_ended,omitempty"`
	// StartedAt is when the window's agent was launched (unix seconds). Set
	// once by the launch bootstrap and never touched by state transitions; it
	// names a bare session "<agent> · started HH:MM" without the monitor.
	StartedAt int64 `json:"started_at,omitempty"`

	// Template is the prompt template a `dispatch --template` launch used
	// (display-only). Empty for every other launch.
	Template string `json:"template,omitempty"`

	// RemoteParent names the controller window that dispatched this one to
	// this host over `agentctl serve` (POST /v1/remote/dispatch); nil for
	// every other launch. The controller is a paired device, not a window on
	// this machine, so SpawnedBy stays empty.
	RemoteParent *RemoteParent `json:"remote_parent,omitempty"`

	// Pane layout metadata (replaces @agentctl_chrome_bar, @agentctl_hud_pane,
	// @agentctl_hud_collapsed tmux window options).
	ChromeBarPane string `json:"chrome_bar_pane,omitempty"`
	HudPane       string `json:"hud_pane,omitempty"`
	HudCollapsed  bool   `json:"hud_collapsed,omitempty"`

	// MainPane is the tmux pane ID of the agent content pane (e.g. "%12") --
	// the pane that is neither the chrome bar nor the HUD pane. It is the
	// authoritative answer to "which pane holds the agent" for callers that would otherwise have to re-derive it with a
	// heuristic. Written once by tmux.LaunchChromeBar (or backfilled by the
	// monitor for windows that already had a chrome bar before this field
	// existed); never changes for the lifetime of a window.
	MainPane string `json:"main_pane,omitempty"`

	// Raw context window usage percentage (0–100). Read by chrome_bar.go.
	// Replaces the rendered tmux-format CtxDisplay string.
	//
	// Written by `agentctl statusline` (internal/statusline): it writes it
	// from the pushed context_window.used_percentage whenever a value is
	// present. The monitor no longer writes it: it uses a fresh pushed value
	// for state.json (see CtxFresh) and otherwise keeps its own
	// tokens.CtxPct-derived value in memory only.
	CtxPct int `json:"ctx_pct,omitempty"`

	// CtxPctSource records who most recently won the right to write CtxPct:
	// "statusline" (the only value written now; legacy records may say
	// "derived"). See CtxFresh.
	CtxPctSource string `json:"ctx_pct_source,omitempty"`

	// CtxPushedAt is when `agentctl statusline` last successfully wrote
	// CtxPct from a pushed used_percentage. Deliberately separate from
	// UpdatedAt, which every writer (including the monitor's own derived
	// write) touches on every Write call -- UpdatedAt alone can't tell "the
	// statusline push landed 30s ago" from "the statusline push landed 3
	// hours ago and something else has written this record since".
	CtxPushedAt time.Time `json:"ctx_pushed_at,omitempty"`

	// ContextWindowSize and ContextTokens mirror
	// context_window.context_window_size and current_usage's input-only
	// total (input + cache_creation + cache_read -- the same numerator
	// used_percentage itself uses, see internal/statusline.Payload.
	// ContextWindow.UsedPercentage) pushed by `agentctl statusline`. Zero
	// when no push has landed or CtxPctSource != "statusline"; the monitor's
	// persistState falls back to tokens.UsableWindow / the last-turn input
	// token count in that case.
	ContextWindowSize int `json:"context_window_size,omitempty"`
	ContextTokens     int `json:"context_tokens,omitempty"`

	// Model is the model ID (e.g. "claude-sonnet-4-20250514") pushed by
	// Claude Code's statusLine payload (model.id). Written only by
	// `agentctl statusline` (internal/statusline).
	Model string `json:"model,omitempty"`

	// CostUSD is the cumulative session cost pushed by Claude Code's
	// statusLine payload (cost.total_cost_usd). Written only by
	// `agentctl statusline` (internal/statusline).
	CostUSD float64 `json:"cost_usd,omitempty"`

	// PendingTool / PendingToolDetail / PendingToolAt record the tool call
	// that is currently in flight: written by hooks.PreTool, cleared by
	// hooks.PostTool / hooks.PostToolFailure. A non-empty PendingTool means a
	// tool started and has not completed -- which, at the moment the
	// Notification hook fires, is exactly the tool the permission prompt is
	// asking about (PreToolUse fires before Claude Code prompts the user).
	// PendingTrust is the one value no tool call writes: see its doc.
	PendingTool       string    `json:"pending_tool,omitempty"`
	PendingToolDetail string    `json:"pending_tool_detail,omitempty"`
	PendingToolAt     time.Time `json:"pending_tool_at,omitempty"`

	// BlockedSince is when this window most recently *entered* the blocked
	// state (not refreshed while it stays blocked), so a repeat notification
	// for a still-pending prompt can report how long it has been waiting.
	BlockedSince time.Time `json:"blocked_since,omitempty"`

	// StateSince is when State last changed value. Stamped by Transact (every
	// writer goes through it), so no writer has to remember to set it.
	StateSince time.Time `json:"state_since,omitempty"`

	// Instance is the window instance name (e.g. "go-engineer:2") and
	// AgentName the base agent name ("go-engineer"). Written when agentctl
	// launches an agent into the window (tmux.LaunchAgent).
	Instance  string `json:"instance,omitempty"`
	AgentName string `json:"agent_name,omitempty"`

	// WorkDir is the agent's working directory, written by hook-session-start
	// from the hook payload cwd.
	WorkDir string `json:"work_dir,omitempty"`

	// WindowIndex is the window's tmux index when hook-session-start last ran
	// (0 = unknown). It is the restore-order fallback once tmux windows are
	// gone; it can go stale when windows are inserted to its left.
	WindowIndex int `json:"window_index,omitempty"`

	// LastToolDetail is the summary of the most recent tool call (the same
	// string PreTool stores as PendingToolDetail), written by PostToolUse so
	// it survives after PendingTool is cleared.
	LastToolDetail string `json:"last_tool_detail,omitempty"`

	// LastText is the tail of the last assistant message (truncated), and
	// TurnCount the number of completed turns. Both are written by
	// hook-check-done in the Update that sets State=idle.
	LastText  string `json:"last_text,omitempty"`
	TurnCount int    `json:"turn_count,omitempty"`

	// Seen records whether the user has looked at the window since it last
	// went done or changed state. Cleared by the state writers, set by
	// set-active-window (see internal/winname). With Done it decides the ✓.
	Seen bool `json:"seen,omitempty"`

	// TurnDone is the display-only "finished a turn" fact for windows that
	// never get Done (bare and the other non-autonomous modes: discuss,
	// review, custom, improve, and records with no mode): set by
	// hook-check-done at the turn end (unless it still waits on working or
	// blocked child windows, see TurnDoneHeld), cleared when the next prompt
	// starts, carried through session restore. With !Seen it shows ✓ like
	// Done does. Nothing else keys on it.
	TurnDone bool `json:"turn_done,omitempty"`

	// TurnDoneHeld records that hook-check-done held back TurnDone because a
	// child window was still working or blocked. When the last such child
	// goes idle or away, winname.ReleaseTurnDone sets TurnDone after all, so
	// the parent does not stay ○ until its next turn. Cleared with TurnDone.
	TurnDoneHeld bool `json:"turn_done_held,omitempty"`

	// Attention is the display-only "needs you" flag (the ! glyph), set at a
	// turn end and cleared when the window goes working again (next prompt,
	// tool call) or on /clear; viewing the window does not clear it. Like
	// TurnDone it never sets Done, so sweep and completion ignore it. Nil
	// when the window does not need the human.
	Attention *Attention `json:"attention,omitempty"`

	// ToolFailures counts consecutive failed tool calls (PostToolUseFailure,
	// not interrupts). A successful tool call or a new prompt resets it. At a
	// turn end, AttentionToolFailures or more raises an "errors" attention.
	ToolFailures int `json:"tool_failures,omitempty"`

	// PendingVerdict is the latest BLOCKED or NEEDS-BRENDAN review verdict a
	// reviewer this window dispatched sent it, kept until the human next
	// types into the window (a peer message does not count) or a later
	// MERGE verdict for the same PR arrives. While set, every turn end raises
	// a "message" attention.
	PendingVerdict *PendingVerdict `json:"pending_verdict,omitempty"`

	// MissedApproval is the latest approval popup (dispatch, cron, template,
	// bash preview) this window issued that nobody answered before its
	// deadline, kept until the human next types into the window (a peer
	// message does not count), /clear, or a later approval in this window is
	// answered. While set, every turn end raises an "approval" attention.
	MissedApproval *MissedApproval `json:"missed_approval,omitempty"`

	// RenderedName is the tmux window name last written by internal/winname.
	// It lets the writers skip the rename when nothing changed.
	RenderedName string `json:"rendered_name,omitempty"`

	// PRNumber and PRURL record the pull request dispatch completion found
	// for this window's branch (internal/dispatch.RunComplete). Zero/empty
	// until completion finds one.
	PRNumber int    `json:"pr_number,omitempty"`
	PRURL    string `json:"pr_url,omitempty"`

	// LogPR is the statusline's incremental pr-link scan cache; see LogPRScan.
	LogPR LogPRScan `json:"log_pr,omitempty"`

	// Review records what a `dispatch --review-pr` window reviews and who
	// wrote it. Set once at launch; the verdict hook reads it.
	Review *ReviewTarget `json:"review,omitempty"`

	// ShortTitle is the window's generated 2-5 word title and its throttle
	// state, written by hook-title (internal/shorttitle), or a human title
	// set from the hub (ShortTitle.Manual).
	ShortTitle ShortTitle `json:"short_title,omitzero"`

	// ClosedBy is the dispatcher window whose close is cascading to this one
	// (close_children): reconcile marks the child just before killing it, so
	// the child's own Finish records the close reason in the closed ledger
	// (internal/closedlog). Cleared again if the kill fails.
	ClosedBy string `json:"closed_by,omitempty"`

	// CompleteFiredAt is when the done-edge completion handlers last fired.
	// Reserved: a later step (done-edge completion) writes it.
	CompleteFiredAt time.Time `json:"complete_fired_at,omitempty"`

	// extra holds JSON keys this binary does not know about, preserved by
	// Read and merged back by Write so an older binary cannot erase fields
	// written by a newer one.
	extra map[string]json.RawMessage
}

// ShortTitle is a generated row title plus what hook-title needs to decide
// whether to generate it again. A window gets a first title and at most one
// refinement; Final records that the refinement was made and the title is
// frozen. Failures never set it. An older record may still carry a
// summary_hash key; it is ignored.
type ShortTitle struct {
	Title string `json:"title,omitempty"`
	// Kind is the work-kind tag ("build", "fix", "review", ...; see internal/shorttitle),
	// empty when the model gave none. Older records have none.
	Kind       string    `json:"kind,omitempty"`
	At         time.Time `json:"at,omitzero"`
	InputHash  string    `json:"input_hash,omitempty"`
	Final      bool      `json:"final,omitempty"`
	RetryAfter time.Time `json:"retry_after,omitzero"`
	Failures   int       `json:"failures,omitempty"`
	// Manual marks a title a human set (the hub's rename). The title
	// pipeline never replaces it: hook-title, the housekeeping backfill and
	// the /clear reset all leave it alone. Manual titles are also Final.
	Manual bool `json:"manual,omitempty"`
}

// Attention reasons (Attention.Reason).
const (
	// AttentionQuestion: the turn ended asking the human something.
	AttentionQuestion = "question"
	// AttentionErrors: the agent looks stuck (an API failure ended the
	// turn, or AttentionToolFailures tool calls in a row failed).
	AttentionErrors = "errors"
	// AttentionMessage: a BLOCKED or NEEDS-BRENDAN review verdict reached
	// this window and the human has not replied since.
	AttentionMessage = "message"
	// AttentionApproval: an approval popup this window issued timed out
	// unanswered and the human has not replied since.
	AttentionApproval = "approval"
	// AttentionTimeout: a cron job's timeout interrupted the run; the agent
	// sits at the prompt and the human can reply.
	AttentionTimeout = "timeout"
)

// AttentionToolFailures is how many consecutive failed tool calls make a turn
// end an "errors" attention. Three: one or two failures are routine (a test
// run, a missing file), three in a row with the turn then ending is an agent
// that gave up.
const AttentionToolFailures = 3

// Attention is why a window needs the human. Detail is a short one-line
// explanation (the question, the error, the verdict) for the hub row detail,
// `status` and the phone.
type Attention struct {
	Reason string    `json:"reason"`
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at,omitzero"`
}

// PendingVerdict is a review verdict waiting on the human (see
// WindowState.PendingVerdict).
type PendingVerdict struct {
	PR      int       `json:"pr"`
	Verdict string    `json:"verdict"`
	At      time.Time `json:"at,omitzero"`
	// Alerted records that this verdict's desktop alert went out, so the
	// "message" attention it raises again at every turn end until the human
	// replies notifies once.
	Alerted bool `json:"alerted,omitempty"`
}

// MissedApproval is an approval popup that timed out unanswered (see
// WindowState.MissedApproval).
type MissedApproval struct {
	// Kind is the gate ("dispatch", "cron job", "prompt template", ...).
	Kind string `json:"kind"`
	// Detail is the one-line command summary the popup showed.
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at,omitzero"`
	// Alerted records that this miss's desktop alert went out, so the
	// "approval" attention it raises again at every turn end notifies once.
	Alerted bool `json:"alerted,omitempty"`
}

// ClearAttention clears the attention flag and the failure streak behind it.
// PendingVerdict and MissedApproval are not touched: only a human prompt
// answers them.
func ClearAttention(w *WindowState) {
	w.Attention = nil
	w.ToolFailures = 0
}

// ErrGone is returned by Transact/Update for a window that was removed
// recently (a fresh tombstone exists). The write is skipped.
var ErrGone = errors.New("windowstate: window removed")

// TombstoneTTL is how long a tombstone blocks writes. tmux recycles window
// IDs (@N), so a tombstone must not block a genuinely new window forever;
// Revive clears it explicitly when a new agent launches.
const TombstoneTTL = 10 * time.Minute

// knownKeys is the set of JSON keys mapped to WindowState fields.
var knownKeys = func() map[string]struct{} {
	m := map[string]struct{}{}
	t := reflect.TypeOf(WindowState{})
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("json")
		if name, _, _ := strings.Cut(tag, ","); name != "" && name != "-" {
			m[name] = struct{}{}
		}
	}
	return m
}()

// ReviewTarget is the pull request a review-pr window reviews, with the
// author's window when dispatch found one. The Author* fields are empty when
// no live window owned the PR's branch.
type ReviewTarget struct {
	PR            int    `json:"pr"`
	Branch        string `json:"branch,omitempty"` // PR head branch
	Repo          string `json:"repo,omitempty"`   // owner/repo
	AuthorWindow  string `json:"author_window,omitempty"`
	AuthorAgent   string `json:"author_agent,omitempty"`
	AuthorSession string `json:"author_session_id,omitempty"`
	AuthorRuntime string `json:"author_runtime_dir,omitempty"`
}

// RemoteParent is the controller-side dispatcher of a window a paired
// controller launched on this host: the controller's device ID and name on
// this host, and the window, Claude session and agent that dispatched it on
// the controller.
type RemoteParent struct {
	ControllerID   string `json:"controller_id,omitempty"`
	ControllerName string `json:"controller_name,omitempty"`
	Window         string `json:"window,omitempty"`
	SessionID      string `json:"session_id,omitempty"`
	Agent          string `json:"agent,omitempty"`
}

// LogPRScan caches the statusline's scan of a session log for its newest
// pr-link record, so each push scans only the bytes appended since the last.
// It is separate from PRNumber/PRURL, which dispatch completion owns.
type LogPRScan struct {
	Path     string `json:"path,omitempty"`
	Offset   int64  `json:"offset,omitempty"` // consumed through here
	Size     int64  `json:"size,omitempty"`   // log size at the last scan
	PRNumber int    `json:"pr_number,omitempty"`
	PRURL    string `json:"pr_url,omitempty"`
}

// clone returns a copy of ws that does not share the extra map.
func (ws WindowState) clone() WindowState {
	if ws.extra != nil {
		m := make(map[string]json.RawMessage, len(ws.extra))
		for k, v := range ws.extra {
			m[k] = v
		}
		ws.extra = m
	}
	if ws.ActiveSubagents != nil {
		m := make(map[string]time.Time, len(ws.ActiveSubagents))
		for k, v := range ws.ActiveSubagents {
			m[k] = v
		}
		ws.ActiveSubagents = m
	}
	return ws
}

// marshal encodes ws, merging preserved unknown keys (struct fields win).
func (ws WindowState) marshal() ([]byte, error) {
	data, err := json.Marshal(ws)
	if err != nil || len(ws.extra) == 0 {
		return data, err
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, err
	}
	for k, v := range ws.extra {
		if _, ok := obj[k]; !ok {
			obj[k] = v
		}
	}
	return json.Marshal(obj)
}

// CtxPctFreshness is how recent a statusline-pushed CtxPct value must be
// (CtxPushedAt) before the monitor treats it as stale and reclaims CtxPct
// for its own tokens.CtxPct-derived fallback. A parked window stops
// producing assistant messages -- and therefore stops pushing -- so a frozen
// ctx% from hours ago is worse than a freshly recomputed one.
const CtxPctFreshness = 5 * time.Minute

// CtxFresh reports whether ws's CtxPct was written by `agentctl statusline`
// and is still within CtxPctFreshness of now. The monitor
// uses this to decide whether to take CtxPct (and the paired
// ContextWindowSize/ContextTokens) from windowstate or its derived value.
func (ws WindowState) CtxFresh(now time.Time) bool {
	if ws.CtxPctSource != "statusline" || ws.CtxPushedAt.IsZero() {
		return false
	}
	return now.Sub(ws.CtxPushedAt) <= CtxPctFreshness
}

// windowsDir is the directory holding per-window state files, and rootDir
// the directory above it from which no path component may be a symlink (the
// runtime dir). Set once by Init; never changed after that.
var (
	windowsDir string
	rootDir    string

	tightenOnce sync.Once
)

// Init sets the windows state directory. Must be called once at startup before
// any other function in this package. paths.Init must be called first.
//
// Without a runtime dir, state goes to a per-user 0700 directory under
// os.TempDir (safefs.PrivateTempDir) rather than a fixed, shared /tmp path.
func Init() {
	if dir := paths.WindowsDir(); dir != "" {
		setDirs(paths.RuntimeDir(), dir)
		return
	}
	tmp, err := safefs.PrivateTempDir()
	if err != nil {
		logging.Log("windowstate: no runtime dir and no private temp dir: %v", err)
		setDirs("", "")
		return
	}
	setDirs(tmp, filepath.Join(tmp, "windows"))
}

// setDirs records the windows dir and its no-symlink root.
func setDirs(root, dir string) {
	rootDir, windowsDir = root, dir
	tightenOnce = sync.Once{}
}

// tightenWindowsDir chmods an existing windows dir (created 0755 by older
// versions) to 0700 once per process: its files carry pending tool command
// text. A symlinked dir is left alone; writes refuse it anyway.
func tightenWindowsDir() {
	tightenOnce.Do(func() {
		if fi, err := os.Lstat(windowsDir); err == nil && fi.IsDir() && fi.Mode().Perm() != 0o700 {
			_ = os.Chmod(windowsDir, 0o700)
		}
	})
}

// Dir returns the windows state directory (set by Init).
func Dir() string {
	return windowsDir
}

// store is one windows directory and its no-symlink root. The package-level
// functions use the one Init set (local); UpdateIn builds one for another
// project's runtime dir, so cross-session writers never rebind the globals.
type store struct {
	root, dir string
}

// local is the store Init set up for this process's project.
func local() store { return store{root: rootDir, dir: windowsDir} }

// filePath returns the path to the state file for windowID (e.g. "@97" → "<dir>/@97.json").
func filePath(windowID string) string { return local().filePath(windowID) }

func (s store) filePath(windowID string) string {
	// windowID characters like "@" are valid in filenames on Unix.
	// Sanitize path separators just in case.
	safe := strings.ReplaceAll(windowID, string(filepath.Separator), "_")
	return filepath.Join(s.dir, safe+".json")
}

// Read loads the state file for windowID. Returns a zero-value WindowState
// (not an error) if the file does not exist — callers treat missing state as
// "not yet written by hooks".
//
// It also defensively guards against a corrupt on-disk record where LogPath
// and SessionID have diverged (see checkLogPathConsistency): if the two
// disagree, LogPath is ignored (returned as "") rather than propagated to
// callers. This makes the monitor self-heal from stale records without
// rewriting the file on every read (which would be write-amplification on
// the 500ms monitor tick).
//
// The windows dir sits in the repo-controlled runtime dir, so Read refuses a
// symlinked dir chain or state file (see checkDir) rather than trusting
// whatever a planted link points at.
func Read(windowID string) (WindowState, error) { return local().read(windowID) }

func (s store) read(windowID string) (WindowState, error) {
	if s.dir == "" {
		return WindowState{}, nil
	}
	if err := s.checkDir(); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return WindowState{}, nil
		}
		return WindowState{}, fmt.Errorf("reading window state %s: %w", windowID, err)
	}
	data, err := readNoFollow(s.filePath(windowID))
	if err != nil {
		if os.IsNotExist(err) {
			return WindowState{}, nil
		}
		return WindowState{}, fmt.Errorf("reading window state %s: %w", windowID, err)
	}
	var ws WindowState
	if err := json.Unmarshal(data, &ws); err != nil {
		return WindowState{}, fmt.Errorf("parsing window state %s: %w", windowID, err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err == nil {
		for k, v := range raw {
			if _, ok := knownKeys[k]; !ok {
				if ws.extra == nil {
					ws.extra = map[string]json.RawMessage{}
				}
				ws.extra[k] = v
			}
		}
	}
	if !logPathConsistent(ws.LogPath, ws.SessionID) {
		warnInconsistentLogPath(windowID, ws.LogPath, ws.SessionID)
		ws.LogPath = ""
	}
	return ws, nil
}

// logPathConsistent reports whether logPath is plausibly the log for
// sessionID. claude.LogPath derives the filename directly from the session
// ID, so filepath.Base(logPath) must equal sessionID + ".jsonl" (pi: <timestamp>_<id>.jsonl) -- only the
// basename matters here, never the directory portion. A resumed session
// legitimately logs to the directory where it was originally created (not
// necessarily the window's current cwd), so directory mismatches are
// expected and must NOT be flagged.
//
// Empty LogPath or empty SessionID are not considered inconsistent -- there
// is nothing to compare, so we don't want a false positive.
func logPathConsistent(logPath, sessionID string) bool {
	if logPath == "" || sessionID == "" {
		return true
	}
	return transcript.LogMatchesSession(filepath.Base(logPath), sessionID)
}

// warnedLogPaths tracks (windowID, logPath) pairs we've already warned about
// so the 500ms monitor tick doesn't spam the log for a corrupt record that
// hasn't changed since the last read.
var (
	warnedLogPathsMu sync.Mutex
	warnedLogPaths   = map[string]string{}
)

func warnInconsistentLogPath(windowID, logPath, sessionID string) {
	warnedLogPathsMu.Lock()
	already := warnedLogPaths[windowID] == logPath
	warnedLogPaths[windowID] = logPath
	warnedLogPathsMu.Unlock()
	if already {
		return
	}
	logging.Log("windowstate: ignoring inconsistent log_path for window=%s session=%s log_path=%s (basename mismatch, likely stale)", windowID, sessionID, logPath)
}

// Write atomically writes ws as the state file for windowID (tmp+rename).
// It sets UpdatedAt to the current time before writing.
func Write(windowID string, ws WindowState) error { return local().write(windowID, ws) }

func (s store) write(windowID string, ws WindowState) error {
	if s.dir == "" {
		return fmt.Errorf("windowstate: Init not called")
	}
	ws.UpdatedAt = time.Now()

	data, err := ws.marshal()
	if err != nil {
		return fmt.Errorf("marshaling window state %s: %w", windowID, err)
	}

	// The windows dir lives in the runtime dir inside the user's repository;
	// safefs refuses to write through any symlink a cloned repo planted.
	if err := safefs.WriteFile(s.root, s.filePath(windowID), data, 0o600); err != nil {
		return fmt.Errorf("writing window state %s: %w", windowID, err)
	}
	if s == local() {
		tightenWindowsDir()
	}
	return nil
}

// goneFilePath returns the tombstone path for windowID ("<dir>/@97.gone").
func goneFilePath(windowID string) string { return local().goneFilePath(windowID) }

func (s store) goneFilePath(windowID string) string {
	return strings.TrimSuffix(s.filePath(windowID), ".json") + ".gone"
}

// lockWindow takes the exclusive per-window flock. O_NOFOLLOW: a symlinked
// lock file must not create or open its target. The returned func releases it.
func lockWindow(windowID string) (func(), error) { return local().lockWindow(windowID) }

func (s store) lockWindow(windowID string) (func(), error) {
	lockPath := s.filePath(windowID) + ".lock"
	// PruneSidecars may unlink the lock file while holding it. A waiter that
	// then wins the flock holds an orphaned inode, so it checks the path still
	// names the file it locked and retries on a fresh one otherwise.
	for range 8 {
		lockFile, err := safefs.OpenNoFollow(s.root, lockPath, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, fmt.Errorf("opening lock file for %s: %w", windowID, err)
		}
		// Tighten a lock file created 0644 by an older version. Only chmod when
		// needed: a chmod emits an fsnotify CHMOD event on every lock.
		if fi, serr := lockFile.Stat(); serr != nil || fi.Mode().Perm() != 0o600 {
			_ = lockFile.Chmod(0o600)
		}
		if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
			lockFile.Close() //nolint:errcheck
			return nil, fmt.Errorf("acquiring lock for %s: %w", windowID, err)
		}
		if !lockIsCurrent(lockFile, lockPath) {
			lockFile.Close() //nolint:errcheck // releases the flock
			continue
		}
		return func() {
			syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN) //nolint:errcheck
			lockFile.Close()                                   //nolint:errcheck
		}, nil
	}
	return nil, fmt.Errorf("acquiring lock for %s: lock file kept being replaced", windowID)
}

// lockIsCurrent reports whether path still names the file f has open.
func lockIsCurrent(f *os.File, path string) bool {
	onDisk, err := os.Lstat(path)
	if err != nil {
		return false
	}
	held, err := f.Stat()
	return err == nil && os.SameFile(onDisk, held)
}

// tombstoneFresh reports whether windowID has an unexpired tombstone. An
// expired one is deleted lazily. Callers hold the window lock.
func (s store) tombstoneFresh(windowID string) bool {
	gp := s.goneFilePath(windowID)
	data, err := readNoFollow(gp)
	if err != nil {
		return false
	}
	var at time.Time
	if t, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data))); perr == nil {
		at = t
	} else if fi, serr := os.Lstat(gp); serr == nil {
		at = fi.ModTime()
	}
	if time.Since(at) > TombstoneTTL {
		os.Remove(gp) //nolint:errcheck
		return false
	}
	return true
}

// Transact is Update that also returns copies of the state before and after
// fn, so callers can detect edges (e.g. Done false -> true) atomically. It
// holds the per-window flock for the whole read-modify-write. If the window
// has a fresh tombstone nothing is written and ErrGone is returned.
func Transact(windowID string, fn func(*WindowState)) (old, updated WindowState, err error) {
	return local().transact(windowID, false, fn)
}

// transact is Transact on s. With mustExist, a window with no record gets
// ErrNoRecord and nothing is written (no record is created).
func (s store) transact(windowID string, mustExist bool, fn func(*WindowState)) (old, updated WindowState, err error) {
	return s.transactMaybe(windowID, mustExist, func(ws *WindowState) bool { fn(ws); return true })
}

// transactMaybe is transact where fn reports whether to write: false skips
// the write (and the rename's fsnotify events) and returns the record as read
// under the lock, so a skip never drops another writer's change.
func (s store) transactMaybe(windowID string, mustExist bool, fn func(*WindowState) bool) (old, updated WindowState, err error) {
	if s.dir == "" {
		return old, updated, fmt.Errorf("windowstate: Init not called")
	}
	unlock, err := s.lockWindow(windowID)
	if err != nil {
		return old, updated, err
	}
	defer unlock()

	if s.tombstoneFresh(windowID) {
		// A late hook after Remove: taking the lock recreated the lock file,
		// which nothing would delete. Delete it while still holding it (see
		// Remove).
		os.Remove(s.filePath(windowID) + ".lock") //nolint:errcheck
		return old, updated, ErrGone
	}
	if mustExist {
		if _, err := os.Lstat(s.filePath(windowID)); err != nil {
			os.Remove(s.filePath(windowID) + ".lock") //nolint:errcheck // as above
			return old, updated, ErrNoRecord
		}
	}
	ws, err := s.read(windowID)
	if err != nil {
		return old, updated, err
	}
	old = ws.clone()
	if !fn(&ws) {
		return old, old, nil
	}
	if ws.State != old.State {
		ws.StateSince = time.Now()
	}
	updated = ws.clone()
	if err := s.write(windowID, ws); err != nil {
		return old, updated, err
	}
	return old, updated, nil
}

// Update reads current state, applies fn, and writes back atomically under
// the per-window flock. This is the primary API for hooks. It returns
// ErrGone for a recently removed window.
func Update(windowID string, fn func(*WindowState)) error {
	_, _, err := Transact(windowID, fn)
	return err
}

// UpdateMaybe is Update where fn returns false to skip the write: the file is
// left untouched, so a no-op push causes no filesystem events for watchers.
// fn sees the record as read under the flock. Changes fn made to ws are
// discarded when it returns false.
func UpdateMaybe(windowID string, fn func(*WindowState) bool) error {
	_, _, err := local().transactMaybe(windowID, false, fn)
	return err
}

// Equal reports whether ws and o hold the same data, extra fields included.
func (ws WindowState) Equal(o WindowState) bool { return reflect.DeepEqual(ws, o) }

// ErrNoRecord is returned by UpdateIn for a window with no state file.
var ErrNoRecord = errors.New("windowstate: no record for window")

// UpdateIn is Update against another project's runtime dir (a fleet group's
// RuntimeDir), for cross-session writers such as the hub. It never creates a
// record: a window with none gets ErrNoRecord. Like Read and Write it refuses
// a symlink anywhere from runtimeDir down to the state file.
func UpdateIn(runtimeDir, windowID string, fn func(*WindowState)) error {
	if runtimeDir == "" {
		return fmt.Errorf("windowstate: no runtime dir for %s", windowID)
	}
	s := store{root: runtimeDir, dir: WindowsDirFor(runtimeDir)}
	// Check before locking: taking the lock creates the windows dir and a
	// lock file, which a record-less window must not leave behind.
	if _, err := os.Lstat(s.filePath(windowID)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrNoRecord
		}
		return fmt.Errorf("windowstate: checking record for %s: %w", windowID, err)
	}
	_, _, err := s.transact(windowID, true, fn)
	return err
}

// ReadIn is Read for another project's runtime dir (the "<project>/.agentctl"
// path of a fleet.Group), for readers that follow a window outside their own
// project (the hub's activity HUD). Like Read it never creates anything: a
// missing record, windows dir or runtime dir yields the zero WindowState and
// no error, and it applies the same symlink and log-path consistency guards.
func ReadIn(runtimeDir, windowID string) (WindowState, error) {
	if runtimeDir == "" {
		return WindowState{}, nil
	}
	return store{root: runtimeDir, dir: WindowsDirFor(runtimeDir)}.read(windowID)
}

// Exists reports whether windowID has a state file.
func Exists(windowID string) bool {
	if windowsDir == "" || checkDir() != nil {
		return false
	}
	_, err := os.Lstat(filePath(windowID))
	return err == nil
}

// Revive deletes windowID's tombstone. Call it where a NEW agent starts in a
// window (tmux recycles @N IDs) before its first Update.
func Revive(windowID string) {
	if windowsDir == "" || checkDir() != nil {
		return
	}
	os.Remove(goneFilePath(windowID)) //nolint:errcheck
}

// Remove deletes the state file for windowID under the per-window flock and
// leaves a tombstone so a late hook Update cannot recreate it. It also deletes
// the window's lock file while still holding its flock: a waiter that then
// wins the flock on the unlinked inode sees in lockWindow that the path no
// longer names it and retries on a fresh file, so whoever holds a lock holds
// the inode its path names. PruneSidecars is the backstop for lock files left
// by older versions or a crash.
//
// Nothing is removed when the windows dir chain contains a symlink: deleting
// through one would remove files wherever it points.
func Remove(windowID string) {
	if windowsDir == "" || checkDir() != nil {
		return
	}
	release := lockForRemoval(windowID, "Remove")
	defer release()
	removeLocked(windowID)
}

// Claim atomically removes windowID's record and tombstones it, like Remove,
// but reports whether this caller was the one that removed it, returning the
// record as it was. Of any number of concurrent Claims for the same window
// exactly one returns true, so it is the single point where "this window is
// gone" is acted on once. A successful claim deletes the lock file as Remove
// does.
//
// confirm, when non-nil, runs under the per-window lock after the record is
// found and before it is removed; returning false aborts the claim. A caller
// passes a fresh "is the tmux window really gone" check there: a launch that
// recycled the @N ID holds the same lock to write its new record, so it is
// either seen as live here or its record is written after this claim.
func Claim(windowID string, confirm func() bool) (ws WindowState, claimed bool) {
	if windowsDir == "" || checkDir() != nil {
		return WindowState{}, false
	}
	unlock, err := lockWindow(windowID)
	if err != nil {
		logging.Log("windowstate: Claim %s without lock: %v", windowID, err)
	} else {
		// Deferred in this order so the lock file goes before the unlock.
		defer unlock()
		defer func() {
			if claimed {
				removeLockFile(windowID)
			}
		}()
	}
	if _, err := os.Lstat(filePath(windowID)); err != nil {
		return WindowState{}, false
	}
	if confirm != nil && !confirm() {
		return WindowState{}, false
	}
	ws, _ = Read(windowID) // a corrupt record is still claimed (zero value)
	removeLocked(windowID)
	return ws, true
}

// lockForRemoval takes the window lock for a removal. The returned release
// deletes the lock file, then unlocks; without the lock (logged) it does
// nothing, since the file is not ours to delete.
func lockForRemoval(windowID, op string) func() {
	unlock, err := lockWindow(windowID)
	if err != nil {
		logging.Log("windowstate: %s %s without lock: %v", op, windowID, err)
		return func() {}
	}
	return func() {
		removeLockFile(windowID)
		unlock()
	}
}

// removeLockFile unlinks windowID's lock file. The caller holds its flock, so
// the path names the held inode (lockWindow verified it, and nothing else
// unlinks a lock it does not hold).
func removeLockFile(windowID string) {
	os.Remove(filePath(windowID) + ".lock") //nolint:errcheck
}

// removeLocked deletes windowID's record and leftovers and writes the
// tombstone. The caller holds the window lock and has checked the dir.
func removeLocked(windowID string) {
	fp := filePath(windowID)
	os.Remove(fp)          //nolint:errcheck
	os.Remove(fp + ".tmp") //nolint:errcheck // legacy fixed temp name
	// safefs.WriteFile's temp files: ".<id>.json.<random>.tmp".
	if leftovers, err := filepath.Glob(filepath.Join(windowsDir, "."+globEscape(filepath.Base(fp))+".*.tmp")); err == nil {
		for _, p := range leftovers {
			os.Remove(p) //nolint:errcheck
		}
	}
	stamp := []byte(time.Now().UTC().Format(time.RFC3339Nano))
	if err := safefs.WriteFile(rootDir, goneFilePath(windowID), stamp, 0o600); err != nil {
		logging.Log("windowstate: writing tombstone for %s: %v", windowID, err)
	}
}

// globEscape escapes filepath.Match metacharacters in s.
func globEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)
	return r.Replace(s)
}

// checkDir verifies the windows dir and every directory from rootDir down
// to it are real directories (not symlinks). A missing dir wraps
// os.ErrNotExist.
func checkDir() error { return local().checkDir() }

func (s store) checkDir() error {
	root := s.root
	if root == "" {
		root = s.dir
	}
	return safefs.CheckDir(root, s.dir)
}

// readNoFollow reads path, refusing (ELOOP) when it is a symlink.
func readNoFollow(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck
	return io.ReadAll(f)
}

// RemoveAll removes all window state files. Called at session startup to
// clear stale state from a previous session (window/pane IDs are not stable
// across tmux session restarts).
func RemoveAll() error {
	if windowsDir == "" {
		return nil
	}
	// A symlinked windows dir (or runtime dir) would make this delete every
	// file in the link's target.
	if err := checkDir(); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("reading windows dir: %w", err)
	}
	entries, err := os.ReadDir(windowsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("reading windows dir: %w", err)
	}
	for _, e := range entries {
		os.Remove(filepath.Join(windowsDir, e.Name())) //nolint:errcheck
	}
	return nil
}

// SetDirForTest overrides the windows state directory (which also becomes
// the no-symlink root). Only for use in tests.
func SetDirForTest(dir string) {
	setDirs(dir, dir)
}

// All reads every window state file and returns a map of windowID to
// WindowState. Used by callers that need to enumerate every window's state
// rather than looking one up by a single known ID (e.g. `agentctl cleanup`
// matching worktrees back to the window that dispatched into them). A
// corrupt or unreadable file is skipped rather than failing the whole scan,
// mirroring FindBySessionID.
func All() map[string]WindowState {
	out := make(map[string]WindowState)
	if windowsDir == "" {
		return out
	}
	entries, err := os.ReadDir(windowsDir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		windowID := strings.TrimSuffix(name, ".json")
		ws, err := Read(windowID)
		if err != nil {
			continue
		}
		out[windowID] = ws
	}
	return out
}

// FindBySessionID scans all window state files and returns the windowID
// whose SessionID field matches sessionID. Returns "" if not found.
// Used by hooks that receive a session_id from their payload but not a window_id
// (e.g. hook-session-end, which runs async and may lack TMUX_PANE).
func FindBySessionID(sessionID string) string {
	if sessionID == "" || windowsDir == "" {
		return ""
	}
	entries, err := os.ReadDir(windowsDir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		// Only consider state files; skip .lock, .tmp files.
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		// Derive windowID from filename by stripping the .json suffix.
		windowID := strings.TrimSuffix(name, ".json")
		ws, err := Read(windowID)
		if err != nil {
			continue
		}
		if ws.SessionID == sessionID {
			return windowID
		}
	}
	return ""
}

// ClaimComplete marks w done and reports whether the caller should spawn the
// dispatch completion handler: the window is autonomous and no completion has
// been claimed since the last re-arm. Call it inside Transact so concurrent
// Stop hooks cannot both claim.
func ClaimComplete(w *WindowState, autonomous bool, now time.Time) bool {
	w.Done = true
	if w.ScheduledBy != "" {
		w.ScheduledRunEnded = true
	}
	if !autonomous || !w.CompleteFiredAt.IsZero() {
		return false
	}
	w.CompleteFiredAt = now
	return true
}

// ClearDone clears Done and re-arms completion so the next done edge fires
// again.
func ClearDone(w *WindowState) {
	w.Done = false
	w.CompleteFiredAt = time.Time{}
}

// ClearPendingTrust undoes the launch watcher's folder-trust block: it clears
// the pending fields when they are PendingTrust and, if the window is still
// blocked on it, returns it to idle. It reports whether it changed w. The
// first hook of a session calls it, since that hook running means the trust
// dialog was answered (or never shown).
func ClearPendingTrust(w *WindowState) bool {
	if w.PendingTool != PendingTrust {
		return false
	}
	w.PendingTool, w.PendingToolDetail, w.PendingToolAt = "", "", time.Time{}
	if w.State == "blocked" {
		w.State = "idle"
		w.BlockedSince = time.Time{}
	}
	return true
}

// ReleaseComplete undoes a ClaimComplete stamp (spawn failed) so a later Stop
// can retry. It only clears the stamp if it is still the one at claimedAt.
func ReleaseComplete(windowID string, claimedAt time.Time) error {
	return Update(windowID, func(w *WindowState) {
		if w.CompleteFiredAt.Equal(claimedAt) {
			w.CompleteFiredAt = time.Time{}
		}
	})
}

// HasBusyChild reports whether any record in all is a window dispatched by
// parentID running parentSessionID (spawned_by and spawned_by_session both
// match, not cron-scheduled; the same rule as reconcile.IsChild) that is
// working or blocked. Records of vanished windows are claimed by reconcile, so
// the records passed in are treated as live.
func HasBusyChild(parentID, parentSessionID string, all map[string]WindowState) bool {
	if parentID == "" || parentSessionID == "" {
		return false
	}
	for id, r := range all {
		if id == parentID || r.ScheduledBy != "" ||
			r.SpawnedBy != parentID || r.SpawnedBySession != parentSessionID {
			continue
		}
		if r.State == "working" || r.State == "blocked" {
			return true
		}
	}
	return false
}

// MaxPromptBytes caps WindowState.Prompt.
const MaxPromptBytes = 16 * 1024

// CapPrompt trims s to MaxPromptBytes on a rune boundary.
func CapPrompt(s string) string {
	if len(s) <= MaxPromptBytes {
		return s
	}
	cut := MaxPromptBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
