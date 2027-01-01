package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/nick"
	"github.com/blsmth/agentctl/internal/paths"
	"github.com/blsmth/agentctl/internal/sessions"
	"github.com/blsmth/agentctl/internal/state"
	"github.com/blsmth/agentctl/internal/theme"
	"github.com/blsmth/agentctl/internal/tmux"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// maxLogEntries is the ring buffer size for log entries.
const maxLogEntries = 500

// maxLogLines is the cap for the Logs tab line buffer.
const maxLogLines = 1000

// hudTickInterval is the poll interval for state/log updates.
const hudTickInterval = 500 * time.Millisecond

// Tab index constants.
const (
	tabStream    = 0
	tabAgentLogs = 1
	tabSysLogs   = 2
)

// hudNumTabs is the number of HUD tabs.
const hudNumTabs = 3

// hudTickMsg is sent on each poll tick.
type hudTickMsg struct{}

// HudModel is the Bubble Tea model for the Agent HUD.
//
// It has two hosts. The per-window HUD (NewHudModel) shows one window of its
// own project for its whole life. The follow-hub HUD (NewFollowHudModel)
// shows whichever agent the hub list has selected, in any project, and
// retargets when the selection changes (see followPoll).
type HudModel struct {
	// windowID, session and runtimeDir are the target window. session and
	// runtimeDir are empty for the per-window HUD, meaning this process's own
	// tmux.SessionName and paths.RuntimeDir().
	windowID   string
	session    string
	runtimeDir string
	agentName  string
	// nick is the target window's nick (header display), "" when it has none.
	nick string
	// title is the target's short title (follow mode only; header display).
	title      string
	state      string // "working", "idle", "blocked", "done"
	logPath    string
	logOffset  int64
	logEntries []LogEntry
	scrollTop  int // line offset into streamLineBuffer (stream tab)
	width      int
	height     int
	startTime  time.Time
	done       bool
	// attention is the window's needs-you detail line (fleet.AttentionLine);
	// "" when it does not need the human.
	attention string

	// Stream interactivity state.
	terminalMode    bool         // Stream tab renders as a terminal feed (tool results)
	streamCursor    int          // index into logEntries of selected entry (-1 = no selection)
	expandedEntries map[int]bool // set of logEntry indices that are expanded

	// Pre-rendered stream line buffer (rebuilt whenever entries or expansion changes).
	streamLineBuffer []string      // flat list of rendered lines for the stream viewport
	streamEntryStart []int         // streamEntryStart[i] = first line index for logEntries[i]
	streamLineMeta   []hudLineMeta // wrap metadata per streamLineBuffer line (copy rejoin)

	// Tab state.
	activeTab        int      // 0 = stream, 1 = agent logs, 2 = system logs
	streamAtBottom   bool     // whether Stream tab is pinned to bottom
	agentLogLines    []string // pre-rendered lines for Agent Logs tab
	agentLogScroll   int      // scroll position for Agent Logs tab
	agentLogOffset   int64    // read offset into the agent-specific log
	agentLogAtBottom bool     // whether Agent Logs tab is pinned to bottom

	// System log state.
	sysLogLines    []string // pre-rendered lines for System Logs tab
	sysLogScroll   int      // scroll position for System Logs tab
	sysLogAtBottom bool     // whether System Logs tab is pinned to bottom
	sysLogOffset   int64    // read offset into the global agentctl.log
	sysLogPath     string   // always the global agentctl.log

	// Parsed records behind agentLogLines/sysLogLines (which are the wrapped,
	// rendered lines), and the first display line of each record.
	agentRecs   []logRec
	agentStarts []int
	sysRecs     []logRec
	sysStarts   []int
	// Wrap metadata per rendered log line (copy rejoin).
	agentLineMeta []hudLineMeta
	sysLineMeta   []hudLineMeta
	// showSource toggles the <file:line> column in the log tabs.
	showSource bool

	// sel is the in-app mouse text selection (hud_select.go).
	sel hudSelection
	// selTicking is set while an auto-scroll tick is scheduled. It lives
	// outside sel so clearing a selection cannot start a second tick chain.
	selTicking bool
	// flash is a brief footer message ("copied 3 lines"), shown for
	// flashTicks more poll ticks.
	flash      string
	flashTicks int

	// logPollTick counts consecutive poll ticks where @agentctl_log was
	// not yet set, used to trigger a filesystem-scan fallback.
	logPollTick int
	// agentctlLogPath caches the resolved agentctl log path (session-specific
	// or global fallback). Empty until resolved.
	agentctlLogPath string
	// agentctlSessionID holds the @agentctl_session_id value read from the
	// tmux window option (set by hook-session-start). Empty for pre-hook windows.
	agentctlSessionID string
	// agentctlLogIsGlobal is true when agentctlLogPath is the shared global
	// agentctl.log rather than a per-session file.
	agentctlLogIsGlobal bool
	// agentctlLogErr holds the last error from resolving the agentctl log path.
	agentctlLogErr string

	// reload watches the binary for hot reload.
	reload *reloader

	// follow is the follow-hub state; zero (disabled) for a per-window HUD.
	follow hudFollow
}

// hudFollow is the follow-hub HUD's view of the hub selection.
type hudFollow struct {
	enabled bool
	// read returns the hub's current selection (the selection file).
	read func() (HubSelection, error)
	// windowName returns the tmux name of a window in a session, "" when it
	// does not exist. A seam over tmux.WindowNameIn.
	windowName func(session, windowID string) string
	// sel is the last selection read; a retarget happens when it changes.
	sel HubSelection
	// gone is set when the followed window disappeared while still selected.
	gone bool
	// readErr is set while the selection file is unreadable or corrupt.
	readErr bool
	// aliveIn counts ticks until the next liveness check of the target.
	aliveIn int
	// misses counts consecutive liveness checks that found no window; the
	// target is dropped only at followGoneMisses, so one failed tmux call
	// does not blank the view.
	misses int
}

// followGoneMisses is how many consecutive liveness misses mean the
// followed window is gone.
const followGoneMisses = 2

// followAliveEvery is how many poll ticks pass between tmux liveness checks
// of the followed window (2s at the 500ms tick).
const followAliveEvery = 4

// followTailBytes caps how much of an existing transcript a retarget reads:
// following an agent starts this far from the end of its log, so moving the
// hub cursor across long-running sessions never re-parses whole transcripts.
const followTailBytes = 2 << 20

// NewHudModel creates a new HUD model targeting the given tmux window ID.
func NewHudModel(windowID string) HudModel {
	m := newHudModel(windowID)
	m.reload = newReloader("hud", windowID)
	return m
}

// NewFollowHudModel creates a HUD that follows the hub list's selection (the
// hub selection file) across every project, instead of one window.
func NewFollowHudModel() HudModel {
	m := newHudModel("")
	m.follow = hudFollow{
		enabled:    true,
		read:       readPublishedHubSelection,
		windowName: tmux.WindowNameIn,
	}
	m.reload = newReloader("hud", "follow-hub")
	m.terminalMode = true
	return m
}

// readPublishedHubSelection reads the hub selection file.
func readPublishedHubSelection() (HubSelection, error) {
	path, err := hubSelectionPath()
	if err != nil {
		return HubSelection{}, err
	}
	return readHubSelection(path)
}

func newHudModel(windowID string) HudModel {
	return HudModel{
		windowID:         windowID,
		startTime:        time.Now(),
		width:            80,
		height:           24,
		streamAtBottom:   true,
		agentLogAtBottom: true,
		sysLogAtBottom:   true,
		streamCursor:     -1,
		expandedEntries:  make(map[int]bool),
	}
}

// WithTerminalMode sets the Stream tab's default render mode (the hub's
// follow mode starts in terminal mode). The `t` key toggles it.
func (m HudModel) WithTerminalMode(on bool) HudModel { m.terminalMode = on; return m }

// Reexec reports whether the HUD quit because the binary changed; the caller
// must exec the new image after the program returns.
func (m HudModel) Reexec() bool { return m.reload.triggered() }

// WithoutReload disables hot reload after a failed exec.
func (m HudModel) WithoutReload() HudModel { m.reload.disable(); return m }

// Init starts the first tick.
func (m HudModel) Init() tea.Cmd {
	return hudTick()
}

// hudTick schedules the next poll tick.
func hudTick() tea.Cmd {
	return tea.Tick(hudTickInterval, func(t time.Time) tea.Msg {
		return hudTickMsg{}
	})
}

// Update handles Bubble Tea messages.
func (m HudModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.clearSelection() // re-wrapping moves every cell
		m.rebuildStreamLineBuffer()
		m.clampScroll()
		m.relayoutLogs()
		m.clampAgentLogScroll()
		m.clampSysLogScroll()
		return m, nil

	case tea.KeyPressMsg:
		// Global quit — handled before any tab-specific delegation.
		if msg.String() == "q" || msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		switch msg.String() {
		case "y":
			return m, m.copyKey()
		case "esc":
			if m.sel.state != selNone {
				m.clearSelection()
				return m, nil
			}
		case "j", "k", "up", "down", "ctrl+d", "ctrl+u", "G":
			// Scrolling keeps the selection: it is anchored to the buffer.
			m.selScrolledByHand()
		default:
			// Anything else may re-render the buffer (tabs, expansion,
			// toggles): drop the selection rather than let it drift.
			m.clearSelection()
		}

		// Tab switching is universal: always handled regardless of active tab.
		switch msg.String() {
		case "tab", "shift+tab", "1", "2", "3":
			switch msg.String() {
			case "1":
				m.activeTab = tabStream
			case "2":
				m.activeTab = tabAgentLogs
			case "3":
				m.activeTab = tabSysLogs
			case "shift+tab":
				m.activeTab = (m.activeTab - 1 + hudNumTabs) % hudNumTabs
			default: // tab — cycle forward
				m.activeTab = (m.activeTab + 1) % hudNumTabs
			}
			return m, nil
		}

		// Key handling for Stream / Agent Logs / System Logs tabs.
		switch msg.String() {
		case "s":
			if m.activeTab != tabStream {
				m.showSource = !m.showSource
				m.relayoutLogs()
			}
		case "t":
			if m.activeTab == tabStream {
				m.terminalMode = !m.terminalMode
				m.rebuildStreamLineBuffer()
				m.ensureCursorVisible()
			}

		case "esc":
			if m.activeTab == tabStream && m.streamCursor != -1 {
				// Deactivate cursor (collapse any expansion too).
				m.streamCursor = -1
				m.expandedEntries = make(map[int]bool)
				m.rebuildStreamLineBuffer()
			} else {
				return m, tea.Quit
			}

		case "j", "down":
			switch m.activeTab {
			case tabAgentLogs:
				m.agentLogScroll += 3
				m.clampAgentLogScroll()
				m.agentLogAtBottom = m.isAgentLogAtBottom()
			case tabSysLogs:
				m.sysLogScroll += 3
				m.clampSysLogScroll()
				m.sysLogAtBottom = m.isSysLogAtBottom()
			default: // tabStream
				if m.streamCursor == -1 {
					// Activate cursor at last visible entry.
					m.streamCursor = m.lastVisibleEntry()
					if m.streamCursor < 0 && len(m.logEntries) > 0 {
						m.streamCursor = len(m.logEntries) - 1
					}
				} else if m.streamCursor < len(m.logEntries)-1 {
					m.streamCursor++
				}
				m.rebuildStreamLineBuffer()
				m.ensureCursorVisible()
				m.streamAtBottom = m.isStreamAtBottom()
			}

		case "k", "up":
			switch m.activeTab {
			case tabAgentLogs:
				m.agentLogScroll -= 3
				if m.agentLogScroll < 0 {
					m.agentLogScroll = 0
				}
				m.agentLogAtBottom = false
			case tabSysLogs:
				m.sysLogScroll -= 3
				if m.sysLogScroll < 0 {
					m.sysLogScroll = 0
				}
				m.sysLogAtBottom = false
			default: // tabStream
				if m.streamCursor > 0 {
					m.streamCursor--
					m.rebuildStreamLineBuffer()
					m.ensureCursorVisible()
					m.streamAtBottom = false
				} else if m.streamCursor == -1 {
					// No cursor — scroll up by 3 lines.
					m.scrollTop -= 3
					if m.scrollTop < 0 {
						m.scrollTop = 0
					}
					m.streamAtBottom = false
				}
			}

		case "enter", " ":
			if m.activeTab == tabStream && m.streamCursor != -1 {
				if m.expandedEntries[m.streamCursor] {
					delete(m.expandedEntries, m.streamCursor)
				} else {
					m.expandedEntries[m.streamCursor] = true
				}
				m.rebuildStreamLineBuffer()
				m.ensureCursorVisible()
			}

		case "l", "right":
			if m.activeTab == tabStream && m.streamCursor != -1 {
				if !m.expandedEntries[m.streamCursor] {
					m.expandedEntries[m.streamCursor] = true
					m.rebuildStreamLineBuffer()
					m.ensureCursorVisible()
				}
			}

		case "h", "left":
			if m.activeTab == tabStream && m.streamCursor != -1 {
				if m.expandedEntries[m.streamCursor] {
					delete(m.expandedEntries, m.streamCursor)
					m.rebuildStreamLineBuffer()
					m.ensureCursorVisible()
				} else {
					// Collapse deactivates cursor.
					m.streamCursor = -1
					m.rebuildStreamLineBuffer()
				}
			}

		case "g":
			switch m.activeTab {
			case tabAgentLogs:
				m.agentLogScroll = 0
				m.agentLogAtBottom = false
			case tabSysLogs:
				m.sysLogScroll = 0
				m.sysLogAtBottom = false
			default:
				m.scrollTop = 0
				m.streamCursor = -1
				m.expandedEntries = make(map[int]bool)
				m.rebuildStreamLineBuffer()
			}

		case "G":
			switch m.activeTab {
			case tabAgentLogs:
				m.scrollAgentLogToBottom()
				m.agentLogAtBottom = true
			case tabSysLogs:
				m.scrollSysLogToBottom()
				m.sysLogAtBottom = true
			default:
				m.scrollToBottom()
				m.streamAtBottom = true
			}

		case "ctrl+d":
			switch m.activeTab {
			case tabAgentLogs:
				m.agentLogScroll += m.visibleLines() / 2
				m.clampAgentLogScroll()
				m.agentLogAtBottom = m.isAgentLogAtBottom()
			case tabSysLogs:
				m.sysLogScroll += m.visibleLines() / 2
				m.clampSysLogScroll()
				m.sysLogAtBottom = m.isSysLogAtBottom()
			default:
				m.scrollTop += m.visibleLines() / 2
				m.clampScroll()
				m.streamAtBottom = m.isStreamAtBottom()
			}

		case "ctrl+u":
			switch m.activeTab {
			case tabAgentLogs:
				m.agentLogScroll -= m.visibleLines() / 2
				if m.agentLogScroll < 0 {
					m.agentLogScroll = 0
				}
				m.agentLogAtBottom = false
			case tabSysLogs:
				m.sysLogScroll -= m.visibleLines() / 2
				if m.sysLogScroll < 0 {
					m.sysLogScroll = 0
				}
				m.sysLogAtBottom = false
			default:
				m.scrollTop -= m.visibleLines() / 2
				if m.scrollTop < 0 {
					m.scrollTop = 0
				}
				m.streamAtBottom = false
			}
		}
		return m, nil

	case tea.MouseWheelMsg:
		m.selScrolledByHand()
		m.wheel(msg.Button)
		return m, nil

	case tea.MouseClickMsg:
		// A press clears any selection and, in the body, may start a drag;
		// the click itself keeps its meaning.
		m.selPress(msg)
		if msg.Button == tea.MouseLeft {
			if tab := m.tabAt(msg.X, msg.Y); tab >= 0 {
				m.activeTab = tab
			}
		}
		return m, nil

	case tea.MouseMotionMsg:
		cmd, _ := m.selMotion(msg)
		return m, cmd

	case tea.MouseReleaseMsg:
		return m, m.selRelease(msg)

	case hudSelScrollMsg:
		return m, m.selScrollStep()

	case hudTickMsg:
		if m.reload.due() {
			return m, tea.Quit
		}
		if m.flashTicks > 0 {
			m.flashTicks--
			if m.flashTicks == 0 {
				m.flash = ""
			}
		}
		m.poll()
		return m, hudTick()
	}

	return m, nil
}

// followPoll reads the hub selection and retargets when it changed, and
// periodically checks that the followed window still exists. A missing,
// corrupt or non-agent selection, or a vanished window, leaves no target: the
// HUD then shows its "select an agent" placeholder.
func (m *HudModel) followPoll() {
	sel, err := m.follow.read()
	m.follow.readErr = err != nil
	if err != nil || !sel.valid() {
		sel = HubSelection{}
	}
	if !sel.sameTarget(m.follow.sel) {
		m.follow.sel = sel
		m.follow.gone = false
		m.retarget(sel.Session, sel.RuntimeDir, sel.WindowID)
	}
	m.follow.sel = sel // refresh the display hints
	if m.windowID == "" {
		return
	}
	if sel.Name != "" {
		m.agentName = sel.Name
	}
	m.follow.aliveIn--
	if m.follow.aliveIn > 0 {
		return
	}
	m.follow.aliveIn = followAliveEvery
	name := m.follow.windowName(m.session, m.windowID)
	if name == "" {
		m.follow.misses++
		if m.follow.misses < followGoneMisses {
			m.follow.aliveIn = 1 // confirm on the next tick
			return
		}
		// Still selected but gone: drop the target and keep the selection,
		// so the HUD does not re-adopt it until the hub selects something.
		m.retarget("", "", "")
		m.follow.gone = true
		return
	}
	m.follow.misses = 0
	if m.agentName == "" {
		m.agentName = tmux.AgentNameFromWindowName(name)
	}
}

// retarget points the HUD at a new window and resets every piece of
// per-target state, so nothing of the previous agent (entries, offsets,
// cursor, expansion, log paths, state) leaks into the new view. The System
// Logs tab is per project in follow mode and resets only when the project
// changes.
func (m *HudModel) retarget(session, runtimeDir, windowID string) {
	if runtimeDir != m.runtimeDir {
		m.sysLogPath, m.sysLogOffset, m.sysLogLines = "", 0, nil
		m.sysRecs, m.sysStarts, m.sysLineMeta = nil, nil, nil
		m.sysLogScroll, m.sysLogAtBottom = 0, true
	}
	m.session, m.runtimeDir, m.windowID = session, runtimeDir, windowID
	m.agentName, m.nick, m.title, m.state, m.done, m.attention = "", "", "", "", false, ""
	m.resetTranscript()
	m.follow.aliveIn = 0 // check the new target (and resolve its name) now
	m.follow.misses = 0
}

// resetTranscript drops everything read from the target's transcript and
// agentctl session log: entries, offsets, cursor, expansion, scroll pins and
// the cached paths. retarget uses it, and so does a /clear on the followed
// window (its SessionID and LogPath change under the same window).
func (m *HudModel) resetTranscript() {
	// Tool results pair against logEntries only, so clearing them (and the
	// offset) drops all pairing state from the previous target.
	m.logPath, m.logOffset, m.logEntries, m.logPollTick = "", 0, nil, 0
	m.scrollTop, m.streamAtBottom = 0, true
	m.streamCursor, m.expandedEntries = -1, make(map[int]bool)
	m.streamLineBuffer, m.streamEntryStart, m.streamLineMeta = nil, nil, nil
	m.clearSelection()

	m.agentctlLogPath, m.agentctlSessionID, m.agentctlLogIsGlobal, m.agentctlLogErr = "", "", false, ""
	m.agentLogLines, m.agentLogScroll, m.agentLogOffset, m.agentLogAtBottom = nil, 0, 0, true
	m.agentRecs, m.agentStarts, m.agentLineMeta = nil, nil, nil
}

// transcriptChanged reports whether the followed window's record names a
// different session or transcript than the one being shown (a /clear).
// Empty record fields never count: the hook may not have written them yet.
func (m *HudModel) transcriptChanged(ws windowstate.WindowState) bool {
	if ws.LogPath != "" && m.logPath != "" && ws.LogPath != m.logPath {
		return true
	}
	return ws.SessionID != "" && m.agentctlSessionID != "" && ws.SessionID != m.agentctlSessionID
}

// readTarget reads the target window's windowstate record: from this
// project for a per-window HUD, from the target's runtime dir when following.
func (m *HudModel) readTarget() windowstate.WindowState {
	if m.follow.enabled {
		ws, _ := windowstate.ReadIn(m.runtimeDir, m.windowID)
		return ws
	}
	ws, _ := windowstate.Read(m.windowID)
	return ws
}

// targetLogDir is the target project's agentctl log dir.
func (m *HudModel) targetLogDir() string {
	if m.follow.enabled {
		if m.runtimeDir == "" {
			return ""
		}
		return filepath.Join(m.runtimeDir, "logs")
	}
	return paths.LogDir()
}

// targetSessionLogDir is the target project's per-session agentctl log dir.
func (m *HudModel) targetSessionLogDir() string {
	if m.follow.enabled {
		if m.runtimeDir == "" {
			return ""
		}
		return filepath.Join(m.runtimeDir, "logs", "sessions")
	}
	return paths.SessionLogDir()
}

// targetAgentctlLogPath is the target project's shared agentctl.log.
func (m *HudModel) targetAgentctlLogPath() (string, error) {
	if !m.follow.enabled {
		return agentctlLogPath()
	}
	dir := m.targetLogDir()
	if dir == "" {
		return "", fmt.Errorf("no target project")
	}
	return filepath.Join(dir, "agentctl.log"), nil
}

// followStartOffset is where a follow-mode HUD starts reading a newly linked
// transcript: followTailBytes from its end (TailLog skips the partial first
// line). The per-window HUD reads from the start.
func (m *HudModel) followStartOffset(logPath string) int64 {
	if !m.follow.enabled {
		return 0
	}
	fi, err := os.Stat(logPath)
	if err != nil || fi.Size() <= followTailBytes {
		return 0
	}
	return fi.Size() - followTailBytes
}

// poll reads fresh state from windowstate files and tails the log file.
func (m *HudModel) poll() {
	if m.follow.enabled {
		m.followPoll()
	}
	// Read window state.
	if m.windowID != "" {
		ws := m.readTarget()
		m.nick = nick.Of(ws.Nick, ws.SessionName)
		m.state = ws.State
		if m.state == "" {
			m.state = "idle"
		}
		if ws.Done {
			m.done = true
		}
		m.attention = fleet.AttentionLine(state.AgentState{State: m.state, Attention: ws.Attention})
		if m.follow.enabled {
			if m.transcriptChanged(ws) {
				m.resetTranscript()
			}
			m.title = ws.ShortTitle.Title
			if m.title == "" {
				m.title = m.follow.sel.Title
			}
		}

		// Resolve agent name from window on first poll (follow mode resolves
		// it in followPoll, in the target's own session).
		if m.agentName == "" && !m.follow.enabled {
			m.agentName = tmux.ResolveAgentByWindowID(m.windowID)
		}
		// Always retry log path — late-bound windows (predating hook-session-start
		// or where the hook didn't fire) will have it set by the monitor asynchronously,
		// so we must keep checking.
		if m.logPath == "" && ws.LogPath != "" {
			m.logPath = ws.LogPath
			m.logOffset = m.followStartOffset(m.logPath)
			m.logPollTick = 0
		}
		if m.logPath == "" {
			m.logPollTick++
			// After ~5 seconds of no log path, fall back to a filesystem scan.
			// Never when following: the scan is by agent name across every
			// project and could show another project's log.
			if m.logPollTick >= 10 && m.agentName != "" && !m.follow.enabled {
				if ss, err := sessions.FindSessionsForAgent(m.agentName, 1); err == nil && len(ss) > 0 {
					m.logPath = ss[0].LogFile
				}
			}
		}
	}

	// Tail the log file.
	if m.logPath != "" {
		result, err := TailLog(m.logPath, m.logOffset)
		if err == nil {
			m.logOffset = result.NewOffset
			ApplyToolResults(m.logEntries, result.Results)
			m.logEntries = append(m.logEntries, result.Entries...)
			// Trim ring buffer.
			droppedLines := 0
			if len(m.logEntries) > maxLogEntries {
				trim := len(m.logEntries) - maxLogEntries
				if trim < len(m.streamEntryStart) {
					droppedLines = m.streamEntryStart[trim]
				} else {
					droppedLines = len(m.streamLineBuffer)
				}
				m.logEntries = m.logEntries[trim:]
				m.shiftSelection(tabStream, trim)
				// Adjust cursor index.
				if m.streamCursor >= 0 {
					m.streamCursor -= trim
					if m.streamCursor < 0 {
						m.streamCursor = 0
					}
				}
				// Adjust expandedEntries map (shift keys by trim).
				newExpanded := make(map[int]bool)
				for k, v := range m.expandedEntries {
					if k >= trim {
						newExpanded[k-trim] = v
					}
				}
				m.expandedEntries = newExpanded
			}
			// Rebuild line buffer after entries changed.
			m.rebuildStreamLineBuffer()
			// While selecting, keep the viewport on the same text when
			// lines were dropped from the front.
			if droppedLines > 0 && m.sel.state != selNone && !m.streamAtBottom {
				m.scrollTop = max(m.scrollTop-droppedLines, 0)
			}
			// Auto-scroll to bottom only when pinned to bottom.
			if len(result.Entries) > 0 || len(result.Results) > 0 {
				if m.streamAtBottom {
					m.scrollToBottom()
					// Keep cursor pinned to last entry when at bottom.
					if m.streamCursor != -1 && len(m.logEntries) > 0 {
						m.streamCursor = len(m.logEntries) - 1
						m.rebuildStreamLineBuffer()
					}
				} else {
					m.clampScroll()
				}
			}
		}
	}

	// Always resolve the global system log path (instance-aware).
	if m.sysLogPath == "" {
		if p, err := m.targetAgentctlLogPath(); err == nil {
			m.sysLogPath = p
		}
	}

	// Resolve the agent-specific log path once (cached in agentctlLogPath).
	// Prefer the session-specific log (.agentctl/logs/sessions/<id>.log)
	// derived from @agentctl_session_id; fall back to the global agentctl.log
	// once the agent name is known (indicating hooks either ran or won't run).
	if m.agentctlLogPath == "" {
		// Try to read the session ID pinned by hook-session-start via windowstate.
		if m.windowID != "" && m.agentctlSessionID == "" {
			ws := m.readTarget()
			if ws.SessionID != "" {
				m.agentctlSessionID = ws.SessionID
			}
		}
		if m.agentctlSessionID != "" {
			// Session-specific log path.
			sessionLogDir := m.targetSessionLogDir()
			if sessionLogDir == "" {
				m.agentctlLogErr = "paths not initialized"
			} else {
				m.agentctlLogPath = filepath.Join(sessionLogDir, m.agentctlSessionID+".log")
				m.agentctlLogIsGlobal = false
				m.agentctlLogErr = ""
			}
		} else if m.agentName != "" {
			// agentName is resolved but no session ID — pre-hook window.
			// Fall back to the global (instance-aware) agentctl.log.
			p, err := m.targetAgentctlLogPath()
			if err != nil {
				m.agentctlLogErr = "could not resolve log path: " + err.Error()
			} else {
				m.agentctlLogPath = p
				m.agentctlLogIsGlobal = true
				m.agentctlLogErr = ""
			}
		}
	}

	// Tail the agent-specific log for the Agent Logs tab.
	// Only tail if the path is resolved AND it is NOT the global fallback.
	if m.agentctlLogPath != "" && !m.agentctlLogIsGlobal {
		newLines, newOffset, _ := TailAgentctlLog(m.agentctlLogPath, m.agentLogOffset)
		if len(newLines) > 0 {
			m.agentLogOffset = newOffset
			m.appendLog(m.agentPane(), newLines)
		}
	}

	// Tail the global system log for the System Logs tab.
	if m.sysLogPath != "" {
		newLines, newOffset, _ := TailAgentctlLog(m.sysLogPath, m.sysLogOffset)
		if len(newLines) > 0 {
			m.sysLogOffset = newOffset
			m.appendLog(m.sysPane(), newLines)
		}
	}
}

// visibleLines returns the number of log lines that fit in the viewport.
func (m *HudModel) visibleLines() int {
	// Header: 1, tab bar: 1, footer: 1 (hints only) + 2 extra = 5 chrome lines.
	lines := m.height - 5
	if lines < 1 {
		lines = 1
	}
	return lines
}

// rebuildStreamLineBuffer re-renders the full stream line buffer from logEntries,
// accounting for cursor selection and expansion state.
func (m *HudModel) rebuildStreamLineBuffer() {
	w := m.width
	if w < 20 {
		w = 20
	}
	logWidth := w - 2
	if logWidth < 10 {
		logWidth = 10
	}

	m.streamLineBuffer = m.streamLineBuffer[:0]
	m.streamLineMeta = m.streamLineMeta[:0]
	m.streamEntryStart = make([]int, len(m.logEntries))
	add := func(line string, lm hudLineMeta) {
		lm.indent++ // the leading pane margin is layout too

		m.streamLineBuffer = append(m.streamLineBuffer, " "+line)
		m.streamLineMeta = append(m.streamLineMeta, lm)
	}

	for i, e := range m.logEntries {
		m.streamEntryStart[i] = len(m.streamLineBuffer)
		selected := m.streamCursor == i
		if m.terminalMode {
			lines, meta := renderTerminalEntryMeta(e, logWidth, selected, m.expandedEntries[i])
			for j, l := range lines {
				var lm hudLineMeta
				if j < len(meta) {
					lm = meta[j]
				}
				add(l, lm)
			}
			continue
		}
		add(m.renderEntry(e, logWidth, selected), hudLineMeta{})
		if m.expandedEntries[i] {
			for _, dl := range renderExpandedDetail(e, logWidth) {
				add(dl, hudLineMeta{})
			}
		}
	}
}

// lastVisibleEntry returns the index of the last logEntry whose first line
// is within the current viewport (scrollTop .. scrollTop+visible-1).
func (m *HudModel) lastVisibleEntry() int {
	if len(m.logEntries) == 0 {
		return -1
	}
	bottomLine := m.scrollTop + m.visibleLines() - 1
	last := 0
	for i, startLine := range m.streamEntryStart {
		if startLine <= bottomLine {
			last = i
		}
	}
	return last
}

// ensureCursorVisible scrolls the viewport so the cursor entry is visible.
func (m *HudModel) ensureCursorVisible() {
	if m.streamCursor < 0 || m.streamCursor >= len(m.streamEntryStart) {
		return
	}
	cursorLine := m.streamEntryStart[m.streamCursor]
	visible := m.visibleLines()
	if cursorLine < m.scrollTop {
		m.scrollTop = cursorLine
	}
	if cursorLine >= m.scrollTop+visible {
		m.scrollTop = cursorLine - visible + 1
	}
	// Clamp.
	totalLines := len(m.streamLineBuffer)
	max := totalLines - visible
	if max < 0 {
		max = 0
	}
	if m.scrollTop > max {
		m.scrollTop = max
	}
	if m.scrollTop < 0 {
		m.scrollTop = 0
	}
}

// clampScroll ensures scrollTop stays within valid bounds (line-based).
func (m *HudModel) clampScroll() {
	max := len(m.streamLineBuffer) - m.visibleLines()
	if max < 0 {
		max = 0
	}
	if m.scrollTop > max {
		m.scrollTop = max
	}
	if m.scrollTop < 0 {
		m.scrollTop = 0
	}
}

// scrollToBottom pins the scroll to the last line.
func (m *HudModel) scrollToBottom() {
	max := len(m.streamLineBuffer) - m.visibleLines()
	if max < 0 {
		max = 0
	}
	m.scrollTop = max
}

// isStreamAtBottom returns true if scrollTop is at the last possible position.
func (m *HudModel) isStreamAtBottom() bool {
	max := len(m.streamLineBuffer) - m.visibleLines()
	if max < 0 {
		max = 0
	}
	return m.scrollTop >= max
}

// clampAgentLogScroll ensures agentLogScroll stays within valid bounds.
func (m *HudModel) clampAgentLogScroll() {
	max := len(m.agentLogLines) - m.visibleLines()
	if max < 0 {
		max = 0
	}
	if m.agentLogScroll > max {
		m.agentLogScroll = max
	}
	if m.agentLogScroll < 0 {
		m.agentLogScroll = 0
	}
}

// isAgentLogAtBottom returns true if agentLogScroll is at the last possible position.
func (m *HudModel) isAgentLogAtBottom() bool {
	max := len(m.agentLogLines) - m.visibleLines()
	if max < 0 {
		max = 0
	}
	return m.agentLogScroll >= max
}

// scrollAgentLogToBottom pins agentLogScroll to the last line of the Agent Logs tab.
func (m *HudModel) scrollAgentLogToBottom() {
	max := len(m.agentLogLines) - m.visibleLines()
	if max < 0 {
		max = 0
	}
	m.agentLogScroll = max
}

// clampSysLogScroll ensures sysLogScroll stays within valid bounds.
func (m *HudModel) clampSysLogScroll() {
	max := len(m.sysLogLines) - m.visibleLines()
	if max < 0 {
		max = 0
	}
	if m.sysLogScroll > max {
		m.sysLogScroll = max
	}
	if m.sysLogScroll < 0 {
		m.sysLogScroll = 0
	}
}

// isSysLogAtBottom returns true if sysLogScroll is at the last possible position.
func (m *HudModel) isSysLogAtBottom() bool {
	max := len(m.sysLogLines) - m.visibleLines()
	if max < 0 {
		max = 0
	}
	return m.sysLogScroll >= max
}

// scrollSysLogToBottom pins sysLogScroll to the last line of the System Logs tab.
func (m *HudModel) scrollSysLogToBottom() {
	max := len(m.sysLogLines) - m.visibleLines()
	if max < 0 {
		max = 0
	}
	m.sysLogScroll = max
}

// View renders the complete HUD.
func (m HudModel) View() tea.View {
	w := m.width
	if w < 20 {
		w = 20
	}

	// Mini mode: only render footer when height is very small.
	if m.height <= 5 {
		v := tea.NewView(m.renderMiniFooter(w))
		v.AltScreen = true
		return v
	}

	var sb strings.Builder

	// ── Header bar ──────────────────────────────────────────────────────────
	sb.WriteString(m.renderHeader(w))
	sb.WriteByte('\n')

	// ── Tab bar ─────────────────────────────────────────────────────────────
	sb.WriteString(m.renderTabBar(w))
	sb.WriteByte('\n')

	// ── Viewport ─────────────────────────────────────────────────────────────
	visible := m.visibleLines()
	rendered := 0

	switch m.activeTab {
	case tabAgentLogs:
		// Agent Logs tab: render per-agent session log lines.
		if len(m.agentLogLines) == 0 {
			hint := m.emptyAgentLogsHint()
			sb.WriteString(hudEmptyStateStyle.Render(" " + hint))
			sb.WriteByte('\n')
			rendered++
		} else {
			end := m.agentLogScroll + visible
			if end > len(m.agentLogLines) {
				end = len(m.agentLogLines)
			}
			for i := m.agentLogScroll; i < end; i++ {
				sb.WriteString(m.renderSelected(i, m.agentLogLines[i]))
				sb.WriteByte('\n')
				rendered++
			}
		}

	case tabSysLogs:
		// System Logs tab: render global agentctl.log lines.
		if len(m.sysLogLines) == 0 {
			hint := m.emptySysLogsHint()
			sb.WriteString(hudEmptyStateStyle.Render(" " + hint))
			sb.WriteByte('\n')
			rendered++
		} else {
			end := m.sysLogScroll + visible
			if end > len(m.sysLogLines) {
				end = len(m.sysLogLines)
			}
			for i := m.sysLogScroll; i < end; i++ {
				sb.WriteString(m.renderSelected(i, m.sysLogLines[i]))
				sb.WriteByte('\n')
				rendered++
			}
		}

	default: // tabStream
		// Stream tab: render from pre-built line buffer.
		if len(m.logEntries) == 0 {
			hint := m.emptyStreamHint()
			sb.WriteString(hudEmptyStateStyle.Render(" " + hint))
			sb.WriteByte('\n')
			rendered++
		} else {
			end := m.scrollTop + visible
			if end > len(m.streamLineBuffer) {
				end = len(m.streamLineBuffer)
			}
			for i := m.scrollTop; i < end; i++ {
				sb.WriteString(m.renderSelected(i, m.streamLineBuffer[i]))
				sb.WriteByte('\n')
				rendered++
			}
		}
	}

	// Pad remaining lines.
	for rendered < visible {
		sb.WriteByte('\n')
		rendered++
	}

	// ── Footer bar ──────────────────────────────────────────────────────────
	sb.WriteString(m.renderFooter(w))

	v := tea.NewView(sb.String())
	v.AltScreen = true
	// The wheel scrolls the feed instead of dropping tmux into copy mode over
	// the alt screen, tab labels are clickable, and a drag in the body
	// selects text inside this pane (hud_select.go): the terminal's bypass
	// modifier would select across every pane of the window.
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

// hudWheelLines is how far one wheel notch scrolls.
const hudWheelLines = 3

// wheel scrolls the active tab by one notch. Only the follow-hub HUD asks
// for mouse events, so the per-window HUD never sees these.
func (m *HudModel) wheel(b tea.MouseButton) {
	switch b {
	case tea.MouseWheelUp:
		m.scrollBy(-hudWheelLines)
	case tea.MouseWheelDown:
		m.scrollBy(hudWheelLines)
	}
}

// setAtBottom sets a tab's pinned-to-bottom flag.
func (m *HudModel) setAtBottom(tab int, v bool) {
	switch tab {
	case tabAgentLogs:
		m.agentLogAtBottom = v
	case tabSysLogs:
		m.sysLogAtBottom = v
	default:
		m.streamAtBottom = v
	}
}

// scrollBy scrolls the active tab by delta lines and re-pins it when that
// reaches the bottom.
func (m *HudModel) scrollBy(delta int) {
	switch m.activeTab {
	case tabAgentLogs:
		m.agentLogScroll = max(m.agentLogScroll+delta, 0)
		m.clampAgentLogScroll()
		m.agentLogAtBottom = m.isAgentLogAtBottom()
	case tabSysLogs:
		m.sysLogScroll = max(m.sysLogScroll+delta, 0)
		m.clampSysLogScroll()
		m.sysLogAtBottom = m.isSysLogAtBottom()
	default:
		m.scrollTop = max(m.scrollTop+delta, 0)
		m.clampScroll()
		m.streamAtBottom = m.isStreamAtBottom()
	}
}

// nickBadge is the header's nick after the agent name ("" without one).
func (m HudModel) nickBadge() string {
	if m.nick == "" {
		return ""
	}
	return hudHeaderSepStyle.Render(m.nick + " ")
}

// renderHeader builds the top status bar.
func (m HudModel) renderHeader(w int) string {
	if m.followIdle() {
		left := hudHeaderNameStyle.Render(" activity ")
		fill := w - lipgloss.Width(left)
		if fill < 0 {
			fill = 0
		}
		return ansi.Truncate(left+hudHeaderFillStyle.Render(strings.Repeat("─", fill)), w, "")
	}
	name := m.agentName
	if name == "" {
		name = m.windowID
	}

	stateBadge := m.stateLabel()

	// Build left portion: name (+ title when following) + state badge.
	left := hudHeaderNameStyle.Render(" "+name+" ") + m.nickBadge() +
		hudHeaderSepStyle.Render(" ─ ") +
		stateBadge
	if m.title != "" {
		title := m.title
		if room := w - lipgloss.Width(left) - 4; room < lipgloss.Width(title) {
			title = truncateHudTitle(title, room)
		}
		if title != "" {
			left += hudHeaderSepStyle.Render(" ─ ") + hudHeaderNameStyle.Render(title)
		}
	}

	// Fill to the right (metrics moved to footer).
	leftW := lipgloss.Width(left)
	fill := w - leftW
	if fill < 0 {
		fill = 0
	}
	// Clip to the pane width: a long name wraps otherwise, pushing the tab bar
	// off its row.
	return ansi.Truncate(left+hudHeaderFillStyle.Render(strings.Repeat("─", fill)), w, "")
}

// tabBarRow is the screen row of the tab bar: directly below the header,
// whatever height the header actually renders at.
func (m HudModel) tabBarRow(w int) int {
	return lipgloss.Height(m.renderHeader(w))
}

// hudTabSpan is the horizontal extent [x0, x1) of one tab label.
type hudTabSpan struct {
	tab    int
	x0, x1 int
}

// tabLabels returns the plain (unstyled) label of each tab; the active tab is
// bracketed.
func (m HudModel) tabLabels() [hudNumTabs]string {
	names := [hudNumTabs]string{"Stream", "Agent Logs", "System Logs"}
	var out [hudNumTabs]string
	for i, n := range names {
		if i == m.activeTab {
			out[i] = "[" + n + "]"
		} else {
			out[i] = " " + n + " "
		}
	}
	return out
}

// hudTabSpans lays the labels out left to right (one leading cell, one cell
// between labels) and clips them to width w. Labels fully past w are dropped.
// renderTabBar and tabAt both use it so they cannot drift.
func (m HudModel) hudTabSpans(w int) []hudTabSpan {
	var spans []hudTabSpan
	x := 1
	for i, l := range m.tabLabels() {
		lw := lipgloss.Width(l)
		if x >= w {
			break
		}
		spans = append(spans, hudTabSpan{tab: i, x0: x, x1: min(x+lw, w)})
		x += lw + 1
	}
	return spans
}

// tabAt returns the tab under screen cell (x, y), or -1.
func (m HudModel) tabAt(x, y int) int {
	w := max(m.width, 20)
	if m.height <= 5 || y != m.tabBarRow(w) {
		return -1
	}
	for _, sp := range m.hudTabSpans(w) {
		if x >= sp.x0 && x < sp.x1 {
			return sp.tab
		}
	}
	return -1
}

// renderTabBar builds the tab bar line shown below the header.
func (m HudModel) renderTabBar(w int) string {
	labels := m.tabLabels()
	var sb strings.Builder
	sb.WriteByte(' ')
	for _, sp := range m.hudTabSpans(w) {
		if sp.tab > 0 {
			sb.WriteByte(' ')
		}
		style := hudTabInactiveStyle
		if sp.tab == m.activeTab {
			style = hudTabActiveStyle
		}
		sb.WriteString(style.Render(ansi.Truncate(labels[sp.tab], sp.x1-sp.x0, "")))
	}
	tabs := sb.String()
	fill := w - lipgloss.Width(tabs)
	if fill < 0 {
		fill = 0
	}
	return tabs + hudHeaderFillStyle.Render(strings.Repeat(" ", fill))
}

// stateLabel returns a styled state badge.
func (m HudModel) stateLabel() string {
	s := m.state
	if m.done {
		s = "done"
	}
	switch s {
	case "working":
		return hudStateWorkingStyle.Render(" ● Working ")
	case "blocked":
		return hudStateBlockedStyle.Render(" ⏸ Blocked ")
	}
	if m.attention != "" {
		return hudStateAttentionStyle.Render(" ! Needs you ")
	}
	switch s {
	case "done":
		return hudStateDoneStyle.Render(" ✓ Done ")
	default: // idle, empty
		return hudStateIdleStyle.Render(" ○ Idle ")
	}
}

// renderEntry formats a single log entry for display.
// selected = true renders the entry with a highlight and a hollow arrow for tool_calls.
func (m HudModel) renderEntry(e LogEntry, width int, selected bool) string {
	ts := hudTimeStyle.Render(e.Timestamp.Format("15:04:05"))

	summary := e.Summary
	if selected && e.Kind == "tool_call" {
		// Swap filled ▶ for hollow ▷ to indicate selection.
		summary = strings.Replace(summary, "▶ ", "▷ ", 1)
	}

	style := e.Style
	if selected {
		style = hudSelectedStyle
	}

	// Calculate available width for summary.
	tsW := lipgloss.Width(ts)
	available := width - tsW - 2 // 2 for spacing
	if available < 10 {
		available = 10
	}

	// Truncate summary if needed.
	plainSummary := summary
	if lipgloss.Width(plainSummary) > available {
		runes := []rune(plainSummary)
		for len(runes) > 0 && lipgloss.Width(string(runes)) > available-1 {
			runes = runes[:len(runes)-1]
		}
		plainSummary = string(runes) + "…"
	}
	rendered := style.Render(plainSummary)

	return ts + "  " + rendered
}

// renderExpandedDetail renders the detail block for an expanded log entry.
// Returns a slice of lines (without leading " " — caller adds that).
// Each line is pre-styled and ready to append to the stream line buffer.
func renderExpandedDetail(e LogEntry, width int) []string {
	// Indent aligns detail block with summary text (after "HH:MM:SS  ").
	const indent = "          " // 10 spaces
	const indentLen = 10

	// Box inner width = space available after indent, border char, and a space.
	boxInnerWidth := width - indentLen - 3 // "│ " (2) + 1 right margin
	if boxInnerWidth < 10 {
		boxInnerWidth = 10
	}

	var contentLines []string
	switch e.Kind {
	case "tool_call":
		if len(e.FullInput) == 0 {
			contentLines = []string{"(no input data)"}
		} else {
			contentLines = renderToolInputLines(e.ToolName, e.FullInput, boxInnerWidth)
		}
	default: // "text", "user", "system"
		text := e.FullText
		if text == "" {
			text = "(empty)"
		}
		contentLines = hudWrapText(text, boxInnerWidth)
		if e.Kind == "message" && e.IsError && e.Output != "" {
			contentLines = append(contentLines, hudWrapText("✗ "+oneLine(e.Output), boxInnerWidth)...)
		}
	}

	// Cap at 20 content lines.
	const maxDetailLines = 20
	if len(contentLines) > maxDetailLines {
		contentLines = contentLines[:maxDetailLines]
		contentLines = append(contentLines, "… (truncated)")
	}

	borderH := strings.Repeat("─", boxInnerWidth+1)
	top := indent + hudDetailBorderStyle.Render("┌"+borderH)
	bottom := indent + hudDetailBorderStyle.Render("└"+borderH)

	lines := []string{top}
	for _, cl := range contentLines {
		lines = append(lines, indent+hudDetailBorderStyle.Render("│")+" "+cl)
	}
	lines = append(lines, bottom)
	return lines
}

// renderToolInputLines renders the FullInput map as key: value lines for a tool call.
func renderToolInputLines(toolName string, input map[string]any, width int) []string {
	if len(input) == 0 {
		return []string{"(no input data)"}
	}

	// Define display order per tool.
	priority := toolKeyPriority(toolName)
	rendered := make(map[string]bool)
	var lines []string

	for _, key := range priority {
		val, ok := input[key]
		if !ok {
			continue
		}
		rendered[key] = true
		lines = append(lines, renderInputKV(key, val, width)...)
	}

	// Remaining keys alphabetically.
	var rest []string
	for k := range input {
		if !rendered[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, key := range rest {
		lines = append(lines, renderInputKV(key, input[key], width)...)
	}

	return lines
}

// toolKeyPriority returns the preferred display order of input keys for a given tool.
func toolKeyPriority(toolName string) []string {
	switch toolName {
	case "Bash":
		return []string{"command", "description"}
	case "Edit":
		return []string{"file_path", "old_string", "new_string", "description"}
	case "Read":
		return []string{"file_path", "offset", "limit"}
	case "Write":
		return []string{"file_path", "content"}
	case "Grep":
		return []string{"pattern", "path", "glob", "type"}
	case "Glob":
		return []string{"pattern", "path"}
	case "Agent":
		return []string{"description", "prompt"}
	default:
		return nil
	}
}

// renderInputKV formats a single key/value pair, potentially spanning multiple lines.
func renderInputKV(key string, val any, width int) []string {
	strVal := fmt.Sprintf("%v", val)

	keyLabel := hudDetailKeyStyle.Render(key + ": ")

	switch key {
	case "file_path":
		abbrev := abbreviateHudPath(strVal)
		return []string{keyLabel + hudDetailValueStyle.Render(abbrev)}

	case "old_string", "new_string":
		return renderMultilineKV(key, strVal, width, 10)

	case "command":
		return renderMultilineKV(key, strVal, width, 20)

	case "description", "content", "prompt":
		return renderMultilineKV(key, strVal, width, 15)

	default:
		// Single-line value, truncate if needed.
		valueWidth := width - lipgloss.Width(keyLabel)
		if valueWidth < 5 {
			valueWidth = 5
		}
		v := strVal
		if len(v) > valueWidth {
			v = v[:valueWidth-1] + "…"
		}
		return []string{keyLabel + hudDetailValueStyle.Render(v)}
	}
}

// renderMultilineKV renders a key with a potentially multi-line string value.
// maxLines caps how many value lines are shown; extra lines show "… (N more lines)".
func renderMultilineKV(key, val string, width, maxLines int) []string {
	valueLines := strings.Split(val, "\n")
	total := len(valueLines)
	keyLabel := hudDetailKeyStyle.Render(key + ":")

	// Show line count in the key label if multi-line.
	if total > 1 {
		keyLabel = hudDetailKeyStyle.Render(fmt.Sprintf("%s: (%d lines)", key, total))
	}

	// Limit to maxLines.
	shown := valueLines
	truncated := 0
	if len(shown) > maxLines {
		truncated = len(shown) - maxLines
		shown = shown[:maxLines]
	}

	var lines []string
	lines = append(lines, keyLabel)
	for _, vl := range shown {
		// Indent value lines and truncate to width.
		prefix := "  "
		line := prefix + vl
		if len(line) > width {
			line = line[:width-1] + "…"
		}
		lines = append(lines, hudDetailValueStyle.Render(line))
	}
	if truncated > 0 {
		lines = append(lines, hudDetailValueStyle.Render(fmt.Sprintf("  … (%d more lines)", truncated)))
	}

	return lines
}

// hudWrapText wraps text to the given width, splitting on newlines first.
func hudWrapText(text string, width int) []string {
	if width <= 0 {
		width = 40
	}
	var result []string
	for _, paragraph := range strings.Split(text, "\n") {
		if paragraph == "" {
			result = append(result, "")
			continue
		}
		if len(paragraph) <= width {
			result = append(result, paragraph)
			continue
		}
		// Simple word wrap.
		words := strings.Fields(paragraph)
		line := ""
		for _, word := range words {
			if line == "" {
				line = word
			} else if len(line)+1+len(word) <= width {
				line += " " + word
			} else {
				result = append(result, line)
				line = word
			}
		}
		if line != "" {
			result = append(result, line)
		}
	}
	return result
}

// renderMiniFooter renders a compact view for when height <= 5.
// For height <= 2: show only agent name + state.
// For height >= 3: show agent name + state on line 1, keybind hints on line 2.
// Metrics are displayed by ChromeBarModel, not the HUD popup.
func (m HudModel) renderMiniFooter(w int) string {
	name := m.agentName
	if name == "" {
		name = m.windowID
	}
	left := hudHeaderNameStyle.Render(" "+name+" ") + m.nickBadge() +
		hudHeaderSepStyle.Render(" ─ ") +
		m.stateLabel()
	leftW := lipgloss.Width(left)
	fill := w - leftW
	if fill < 0 {
		fill = 0
	}
	nameLine := left + hudHeaderFillStyle.Render(strings.Repeat("─", fill))

	if m.height <= 2 {
		return nameLine
	}

	// height >= 3: line 1 = name + state, line 2 = keybind hints, pad to height.
	hint := "Tab switch · j/k scroll · Ctrl+d/u page · g/G ends · y copy · q quit "
	hintFillW := w - lipgloss.Width(hint)
	if hintFillW < 0 {
		hintFillW = 0
	}
	hintLine := hudFooterFillStyle.Render(strings.Repeat(" ", hintFillW)) +
		hudFooterHintStyle.Render(hint)

	var sb strings.Builder
	sb.WriteString(nameLine)
	sb.WriteByte('\n')
	sb.WriteString(hintLine)
	// Pad remaining lines (height - 2 lines already written).
	for i := 2; i < m.height; i++ {
		sb.WriteByte('\n')
	}
	return sb.String()
}

// renderFooter builds the single-line bottom bar: keybind hints, with a
// brief flash ("copied 3 lines") on the left. Every hint fits 80 columns.
// Metrics have moved to the chrome bar (ChromeBarModel).
func (m HudModel) renderFooter(w int) string {
	var hint string
	switch {
	case m.sel.visible() && m.sel.tab == m.activeTab:
		hint = "y copy again · Esc clear · drag to reselect · q quit "
	case m.activeTab == tabStream && m.streamCursor != -1:
		hint = "↑/↓ navigate · Enter/click expand · h collapse · y copy · Esc · g/G · q quit "
	case m.activeTab == tabStream:
		hint = "Shift+Tab · j/k scroll · Ctrl+d/u · click expand · y copy · t term · q quit "
	default:
		hint = "Tab switch · j/k scroll · Ctrl+d/u page · g/G ends · s source · y copy · q quit "
	}
	left := ""
	if m.flash != "" {
		left = hudFlashStyle.Render(truncateCells(" ✓ "+m.flash+" ", w))
	}
	hint = truncateCells(hint, max(w-lipgloss.Width(left), 0))
	hintFillW := w - lipgloss.Width(left) - lipgloss.Width(hint)
	if hintFillW < 0 {
		hintFillW = 0
	}
	return left + hudFooterFillStyle.Render(strings.Repeat(" ", hintFillW)) +
		hudFooterHintStyle.Render(hint)
}

// followIdle reports whether a follow-hub HUD has no target to show.
func (m HudModel) followIdle() bool { return m.follow.enabled && m.windowID == "" }

// followPlaceholder is the muted line a follow-hub HUD shows with no target.
func (m HudModel) followPlaceholder() string {
	return followPlaceholderText(m.follow.readErr, m.follow.gone)
}

// followPlaceholderText is the muted line a hub follower (the follow-hub HUD,
// the status pane) shows with no target: readErr when the selection file is
// unreadable, gone when the followed window closed.
func followPlaceholderText(readErr, gone bool) string {
	switch {
	case readErr:
		return "Hub selection unavailable — select an agent in the hub"
	case gone:
		return "Window closed — select an agent in the hub"
	}
	return "Select an agent in the hub"
}

// truncateHudTitle cuts s to at most width display cells, with an ellipsis.
func truncateHudTitle(s string, width int) string {
	if width < 2 {
		return ""
	}
	return ansi.Truncate(s, width, "…")
}

// emptyStreamHint returns a diagnostic message for the Stream tab when no
// log entries have been loaded yet.
func (m HudModel) emptyStreamHint() string {
	if m.followIdle() {
		return m.followPlaceholder()
	}
	if m.logPath == "" {
		if m.logPollTick < 10 {
			return "No log linked yet — waiting for @agentctl_log…"
		}
		return "No session log found. Window may predate hook-session-start."
	}
	return "Waiting for activity… (" + m.logPath + ")"
}

// emptyAgentLogsHint returns a diagnostic message for the Agent Logs tab
// when no agent-specific log lines have been loaded yet.
func (m HudModel) emptyAgentLogsHint() string {
	if m.followIdle() {
		return m.followPlaceholder()
	}
	if m.agentctlLogErr != "" {
		return "Log error: " + m.agentctlLogErr
	}
	if m.agentctlSessionID == "" {
		return "No agent-specific log — waiting for session start…"
	}
	if m.agentctlLogIsGlobal {
		return "No agent-specific log — session ID not set"
	}
	return "Waiting for activity… [session: " + m.agentctlSessionID + "]"
}

// emptySysLogsHint returns a diagnostic message for the System Logs tab
// when no global log lines have been loaded yet.
func (m HudModel) emptySysLogsHint() string {
	if m.followIdle() {
		return m.followPlaceholder()
	}
	if m.sysLogPath == "" {
		return "System log path not yet resolved."
	}
	return "Waiting for activity… [global log]"
}

// ── HUD-specific styles ──────────────────────────────────────────────────────

var (
	hudHeaderNameStyle     lipgloss.Style
	hudHeaderSepStyle      lipgloss.Style
	hudHeaderFillStyle     lipgloss.Style
	hudStateWorkingStyle   lipgloss.Style
	hudStateIdleStyle      lipgloss.Style
	hudStateBlockedStyle   lipgloss.Style
	hudStateDoneStyle      lipgloss.Style
	hudStateAttentionStyle lipgloss.Style
	hudFooterFillStyle     lipgloss.Style
	hudFooterHintStyle     lipgloss.Style
	hudTabActiveStyle      lipgloss.Style
	hudTabInactiveStyle    lipgloss.Style
	hudEmptyStateStyle     lipgloss.Style
	hudSelectedStyle       lipgloss.Style
	hudDetailBorderStyle   lipgloss.Style
	hudDetailKeyStyle      lipgloss.Style
	hudDetailValueStyle    lipgloss.Style
	hudSelectionStyle      lipgloss.Style
	hudFlashStyle          lipgloss.Style
)

// initHudStyles initialises HUD-specific styles from the active theme.
func initHudStyles() {
	t := theme.Current()

	hudHeaderNameStyle = lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color(t.Text))

	hudHeaderSepStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Muted))
	hudHeaderFillStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Overlay))

	hudStateWorkingStyle = lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color(t.Green))

	hudStateIdleStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Muted))

	hudStateBlockedStyle = lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color(t.Yellow))

	hudStateAttentionStyle = lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color(t.Orange))

	hudStateDoneStyle = lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color(t.Accent))

	hudFooterFillStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Base))
	hudFooterHintStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Muted))

	hudTabActiveStyle = lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color(t.Text))

	hudTabInactiveStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Subtle))

	hudEmptyStateStyle = lipgloss.NewStyle().
		Italic(true).
		Foreground(lipgloss.Color(t.Muted))

	// Stream interactivity styles.
	hudSelectedStyle = lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color(t.Text))

	hudDetailBorderStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Overlay))
	hudDetailKeyStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Blue))
	hudDetailValueStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Subtle))
	// Mouse text selection: reverse video over the theme's text color, so it
	// reads like a terminal selection on every palette.
	hudSelectionStyle = lipgloss.NewStyle().Reverse(true).Foreground(lipgloss.Color(t.Text))
	hudFlashStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(t.Green))
}

// logPane addresses one log tab's fields so poll, resize and toggles share
// the same layout code.
type logPane struct {
	tab      int
	recs     *[]logRec
	starts   *[]int
	lines    *[]string
	meta     *[]hudLineMeta
	scroll   *int
	atBottom *bool
}

func (m *HudModel) agentPane() logPane {
	return logPane{tabAgentLogs, &m.agentRecs, &m.agentStarts, &m.agentLogLines, &m.agentLineMeta, &m.agentLogScroll, &m.agentLogAtBottom}
}

func (m *HudModel) sysPane() logPane {
	return logPane{tabSysLogs, &m.sysRecs, &m.sysStarts, &m.sysLogLines, &m.sysLineMeta, &m.sysLogScroll, &m.sysLogAtBottom}
}

// anchor returns the record at the top of the viewport and how many display
// lines into it the viewport starts.
func (p logPane) anchor() (rec, intra int) {
	for i, st := range *p.starts {
		if st > *p.scroll {
			break
		}
		rec = i
	}
	if rec < len(*p.starts) {
		intra = *p.scroll - (*p.starts)[rec]
	}
	return rec, intra
}

// layout re-renders the pane at the current width. When pinned to the bottom
// it stays there; otherwise the viewport stays on the anchor record, at the
// same offset inside it (clamped to the record's new height).
func (m *HudModel) layout(p logPane, rec, intra int) {
	if len(*p.recs) == 0 {
		return
	}
	*p.lines, *p.starts, *p.meta = renderLogRecsMeta(*p.recs, m.width, m.showSource)
	maxScroll := max(len(*p.lines)-m.visibleLines(), 0)
	switch {
	case *p.atBottom:
		*p.scroll = maxScroll
	case rec >= 0 && rec < len(*p.starts):
		end := len(*p.lines)
		if rec+1 < len(*p.starts) {
			end = (*p.starts)[rec+1]
		}
		off := min(max(intra, 0), max(end-(*p.starts)[rec]-1, 0))
		*p.scroll = min((*p.starts)[rec]+off, maxScroll)
	default:
		*p.scroll = min(*p.scroll, maxScroll)
	}
}

// appendLog parses raw lines into the pane, collapsing repeats and applying
// the record cap, then re-lays it out keeping the viewport stable.
func (m *HudModel) appendLog(p logPane, raw []string) {
	rec, intra := p.anchor()
	var trimmed int
	*p.recs, trimmed = appendLogRecs(*p.recs, raw)
	m.shiftSelection(p.tab, trimmed)
	if rec < trimmed {
		rec, intra = 0, 0
	} else {
		rec -= trimmed
	}
	m.layout(p, rec, intra)
}

// relayoutLogs re-wraps both log tabs (resize, source toggle).
func (m *HudModel) relayoutLogs() {
	for _, p := range []logPane{m.agentPane(), m.sysPane()} {
		rec, intra := p.anchor()
		m.layout(p, rec, intra)
	}
}
