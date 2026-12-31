// Package cmd — status.go implements the non-interactive agent status query
// surface: `agentctl status`, `status <window>`, `status peek`, and
// `status whoami`.
//
// The hub (`agentctl hub`) already renders this data interactively. What was
// missing was a way to *ask* — from a script, from another agent, or from a
// terminal that is not the hub — "what is every agent doing right now, and
// which ones need me?" Before this, that meant hand-joining `tmux
// list-windows` against jq over .agentctl/windows/*.json, which is easy to get
// subtly wrong in ways that read as authoritative.
package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"charm.land/lipgloss/v2"

	"github.com/blsmth/agentctl/internal/closedlog"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/nick"
	"github.com/blsmth/agentctl/internal/panestate"
	"github.com/blsmth/agentctl/internal/tmux"
	"github.com/blsmth/agentctl/internal/verdicts"
	"github.com/blsmth/agentctl/internal/windowstate"
	"github.com/blsmth/agentctl/internal/winlink"
)

// StatusOptions configures the `agentctl status` listing.
type StatusOptions struct {
	// Local leaves out the paired remote hosts' windows (hosts.RemoteGroups).
	Local   bool
	JSON    bool
	Session string // filter to one tmux session (exact, or a project substring)
	State   string // filter to "blocked" | "working" | "attention" | "idle" | "done"
	Blocked bool   // shorthand for State == "blocked"
	Verify  bool   // capture each pane and flag disagreements with windowstate
	// Children limits the listing to windows dispatched by ChildrenOf (a
	// window reference; "" = the caller's own window). IncludeClosed adds
	// the parent's closed children from the closed ledger.
	Children      bool
	ChildrenOf    string
	IncludeClosed bool
}

// statusJSONRow is the machine-readable shape of one agent window: the shared
// fleet.Window (also served by `agentctl serve`) plus the optional pane check.
type statusJSONRow struct {
	fleet.Window
	PaneVerdict  string `json:"pane_verdict,omitempty"`
	PaneDisagree bool   `json:"pane_disagrees,omitempty"`
	// Identifiers other tools ask tmux or the disk for: the agent's main pane,
	// its Claude Code session name (only once verified), the project and
	// runtime dirs of its home session, and its transcript. Kept off
	// fleet.Window, which is the serve API.
	Pane        string `json:"pane,omitempty"`
	SessionName string `json:"session_name,omitempty"`
	// Nick is the window's short human name ("proud-raven"); a ref the
	// status commands accept.
	Nick        string `json:"nick,omitempty"`
	ProjectDir  string `json:"project_dir,omitempty"`
	RuntimeDir  string `json:"runtime_dir,omitempty"`
	LogPath     string `json:"log_path,omitempty"`
	// Closed marks a child merged in from the closed ledger (--include-closed).
	Closed bool `json:"closed,omitempty"`
}

// jsonRow builds the JSON form of a status row.
func (sr statusRow) jsonRow() statusJSONRow {
	if w := sr.row.Remote; w != nil {
		// A remote window as its host rendered it, with the host and the
		// host-qualified handle the other status commands accept.
		j := statusJSONRow{Window: *w}
		j.Window.Host, j.Window.Handle = sr.group.Host, sr.handle
		return j
	}
	j := statusJSONRow{Window: fleet.ToWindow(sr.row, sr.meta)}
	// Machine surface: window_id stays the key; handle and label are additive.
	j.Window.Label = sr.label
	j.Window.Handle = sr.handle
	j.Closed = sr.closed
	j.Pane = sr.meta.MainPane
	j.Nick = sr.nick()
	if sr.meta.SessionNameVerified {
		j.SessionName = sr.meta.SessionName
	}
	j.ProjectDir, j.RuntimeDir = sr.group.ProjectDir, sr.group.RuntimeDir
	j.LogPath = sr.meta.LogPath
	// Not set by fleet.ToWindow: serve's bus treats any Window change as a
	// render change, and a session id change is not one.
	j.Window.SessionID = sr.row.SessionID
	if pr, repo := j.Window.VerdictTarget(sr.meta); pr > 0 {
		if v, ok := verdicts.Latest(pr, repo); ok {
			j.Window.Verdict = v.Verdict
		}
	}
	if sr.checked {
		j.PaneVerdict = sr.verdict.String()
		j.PaneDisagree = !sr.verdict.AgreesWith(sr.row.State)
	}
	return j
}

// statusRow pairs a fleet row with the windowstate metadata for that window and
// (optionally) a pane verdict.
type statusRow struct {
	row     fleet.Row
	meta    fleet.Meta
	group   fleet.Group
	verdict fleet.PaneVerdict
	checked bool
	// handle is the session's short ID ("" until it has a session ID) and
	// label its human-readable name (fleet.Label).
	handle string
	label  string
	// parent names the dispatcher: its handle, else its agent name while it
	// has no session ID. "" for none or untrusted.
	parent string
	// closed marks a row built from a closed-ledger record.
	closed bool
}

// nick is the row's nick: the window record's (Meta), else the row's own
// (a row built without its record).
func (sr statusRow) nick() string { return firstNonEmpty(sr.meta.Nick, sr.row.Nick) }

// collectStatusRows loads every live session, enriches each row with its
// windowstate metadata, and applies the caller's filters. Unless opts.Local,
// the paired remote hosts' groups follow this machine's.
func collectStatusRows(opts StatusOptions) ([]statusRow, []fleet.Group, error) {
	groups, err := fleet.Load()
	if err != nil {
		return nil, nil, fmt.Errorf("loading agent sessions: %w", err)
	}
	if !opts.Local {
		groups = append(groups, remoteGroupsFn()...)
	}
	return statusRowsFromGroups(groups, opts), groups, nil
}

// statusRowsFromGroups filters rows, joins their captured metadata and
// optionally verifies local panes.
func statusRowsFromGroups(groups []fleet.Group, opts StatusOptions) []statusRow {
	wantState := opts.State
	if opts.Blocked {
		wantState = "blocked"
	}

	ix := loadSessionIndex(groups)
	var rows []statusRow
	for _, g := range groups {
		if opts.Session != "" && !sessionMatches(g, opts.Session) {
			continue
		}
		if g.Host != "" {
			rows = append(rows, remoteStatusRows(g, wantState)...)
			continue
		}
		meta := g.SnapshotMeta()
		for _, r := range g.Rows {
			if !stateMatches(r, wantState) {
				continue
			}
			m := meta[r.WindowID]
			sr := statusRow{row: r, meta: m, group: g,
				handle: ix.HandleFor(r.SessionID), label: fleet.Label(r, fleet.Scope{}),
				parent: parentName(g, ix, m.Parent())}
			if opts.Verify {
				sr.verdict, sr.checked = verifyPane(g.Session, r.WindowID, r.Harness)
			}
			rows = append(rows, sr)
		}
	}
	return rows
}

// parentName is the display form of a dispatcher window of group g.
func parentName(g fleet.Group, ix *fleet.Index, windowID string) string {
	if windowID == "" {
		return ""
	}
	for _, r := range g.Rows {
		if r.WindowID == windowID {
			return firstNonEmpty(ix.HandleFor(r.SessionID), r.Name)
		}
	}
	return ""
}

// loadSessionIndex indexes every session known on this machine: the live rows
// of groups plus the closed ledger. An unreadable ledger only drops closed
// sessions (and so can only shorten handles, never wrongly resolve one).
func loadSessionIndex(groups []fleet.Group) *fleet.Index {
	recs, err := closedLoad(closedNow().Add(-closedlog.MaxAge))
	if err != nil {
		recs = nil
	}
	return fleet.NewIndex(localGroups(groups), recs)
}

// sessionMatches reports whether a group matches a --session filter, accepting
// either the full tmux session name ("agentctl-acme") or the project
// ("acme", "acm").
//
// ⚠️ The substring test runs against the session name with its "agentctl-"
// prefix removed. Every agentctl session is named "agentctl-<project>", so a
// naive strings.Contains(g.Session, want) makes `--session agentctl` match
// every session in existence — a filter that silently returns everything,
// which reads as "no other sessions exist" rather than as a broken filter.
func sessionMatches(g fleet.Group, want string) bool {
	if want == "" {
		return true
	}
	if g.Session == want || g.Project == want {
		return true
	}
	bare := strings.TrimPrefix(g.Session, "agentctl-")
	return strings.Contains(bare, want) || strings.Contains(g.Project, want)
}

// anySessionMatches reports whether a --session filter matches any group.
func anySessionMatches(groups []fleet.Group, want string) bool {
	for _, g := range groups {
		if sessionMatches(g, want) {
			return true
		}
	}
	return false
}

// noSessionHint explains an empty --session result: which sessions are live,
// and that hub view sessions hold windows linked from many projects (their
// own name matches none of those windows' projects).
func noSessionHint(groups []fleet.Group, want string) string {
	var names []string
	for _, g := range groups {
		if g.Host == "" && g.Session != "" {
			names = append(names, g.Session)
		}
	}
	live := "none"
	if len(names) > 0 {
		live = strings.Join(names, ", ")
	}
	return fmt.Sprintf("no live session matches --session %q; live sessions: %s. Hub view sessions (agentctl-hub*) hold linked windows from many projects: filter by project instead.", want, live)
}

// stateMatches applies the --state filter. "done" and "attention" are not
// State values but separate flags, so they are handled explicitly rather than
// by string compare.
func stateMatches(r fleet.Row, want string) bool {
	switch want {
	case "":
		return true
	case "attention":
		return fleet.NeedsAttention(r.AgentState)
	case "done":
		return r.Done
	default:
		return r.State == want
	}
}

// verifyPane captures a window's pane and classifies it. Returns checked=false
// when the pane could not be read, so callers can distinguish "no verdict"
// from "verdict is unknown".
func verifyPane(session, windowID, harnessName string) (fleet.PaneVerdict, bool) {
	text, err := tmux.CapturePane(session, windowID, 60)
	if err != nil {
		return fleet.PaneUnknown, false
	}
	return fleet.ClassifyPaneFor(harnessName, text), true
}

// RunStatus prints the cross-session agent table (or JSON).
func RunStatus(opts StatusOptions) error {
	rows, groups, err := collectStatusRows(opts)
	if err != nil {
		return err
	}
	if opts.Session != "" && !anySessionMatches(groups, opts.Session) {
		fmt.Fprintln(os.Stderr, noSessionHint(groups, opts.Session))
	}
	if opts.Children {
		if rows, err = childRows(rows, groups, opts); err != nil {
			return err
		}
	}

	if opts.JSON {
		return emitStatusJSON(rows)
	}

	notes := hostNotes(groups, statusNow())
	if len(rows) == 0 {
		fmt.Println("No agents match.")
		printHostNotes(os.Stdout, notes)
		return nil
	}

	printStatusTable(os.Stdout, rows, opts)
	printHostNotes(os.Stdout, notes)
	printAttentionSummary(rows)
	return nil
}

// printStatusTable renders the agent table for rows to out.
func printStatusTable(out io.Writer, rows []statusRow, opts StatusOptions) {
	cols := []string{"SESSION", "ID", "NICK", "NAME", "AGENT", "STATE"}
	if opts.Verify {
		cols = append(cols, "PANE")
	}
	cols = append(cols, "CTX", "MODE", "PARENT", "ACTIVITY")

	labels := make([]string, len(rows))
	for i, sr := range rows {
		labels[i] = sr.label
	}
	labels = fleet.UniqueLabels(labels)

	grid := make([][]cell, 0, len(rows)+1)
	for i, sr := range rows {
		c := []cell{
			{text: groupLabel(sr.group), style: cliMuted()},
			{text: dashIfEmpty(sr.handle), style: lipgloss.NewStyle(), window: localWindow(sr)},
			{text: dashIfEmpty(sr.nick()), style: lipgloss.NewStyle()},
			{text: dashIfEmpty(truncateDisplay(labels[i], statusLabelWidth)), style: lipgloss.NewStyle()},
			{text: sr.row.Name, style: cliAccent()},
			staleStateCell(sr.group, stateCell(sr.row)),
		}
		if opts.Verify {
			c = append(c, paneCell(sr))
		}
		c = append(c,
			ctxCell(sr.row.ContextPct),
			cell{text: dashIfEmpty(statusMode(sr.meta)), style: cliMuted()},
			cell{text: dashIfEmpty(sr.parent), style: cliMuted()},
			cell{text: truncateDisplay(fleet.ActivityLine(sr.row), statusActivityWidth), style: cliMuted()},
		)
		if !sr.group.Live() {
			c = dimCells(c) // last known rows of an unreachable host
		}
		grid = append(grid, c)
	}

	printGrid(out, cols, grid)
}

// statusLabelWidth is the NAME column's widest label.
const statusLabelWidth = 40

// statusActivityWidth is the ACTIVITY column's widest line, kept short so the
// table, NICK column (up to 15 wide) included, stays near 180 columns.
const statusActivityWidth = 32

// cell is one table cell: the plain text plus the style to render it with.
// Keeping the two apart is what makes alignment correct — see printGrid.
type cell struct {
	text  string
	style lipgloss.Style
	// window, when set, is a tmux window ID ("@65") the rendered cell is
	// hyperlinked to (see internal/winlink). The link escapes are added after
	// styling and never count toward the column width, which is measured on
	// text alone.
	window string
}

// linkWindow wraps already-styled text in a window hyperlink when stdout is a
// terminal. A variable so tests can force links on regardless of stdout.
var linkWindow = winlink.Text

// render returns the cell styled and, if it names a window, hyperlinked.
func (c cell) render() string {
	out := c.style.Render(c.text)
	if c.window != "" {
		out = linkWindow(c.window, out)
	}
	return out
}

// printGrid renders a table, padding on *visible* width rather than byte
// length.
//
// text/tabwriter cannot be used with styled cells: it measures each cell in
// bytes, and a lipgloss-rendered cell carries ANSI escape sequences that
// occupy bytes but no columns. The more heavily styled a column is, the
// further its rows drift from the header — which is why the first version of
// this table looked ragged only in the columns that were colored. So widths
// are computed from the plain strings, and padding is appended after styling
// (styling never changes visible width).
func printGrid(out io.Writer, headers []string, grid [][]cell) {
	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = lipgloss.Width(h)
	}
	for _, row := range grid {
		for i, c := range row {
			if i < len(widths) {
				if w := lipgloss.Width(c.text); w > widths[i] {
					widths[i] = w
				}
			}
		}
	}

	const gap = 2
	hdr := cliHeaderStyle()
	muted := cliMuted()

	var b strings.Builder
	for i, h := range headers {
		b.WriteString(hdr.Render(h))
		if i < len(headers)-1 {
			b.WriteString(strings.Repeat(" ", widths[i]-lipgloss.Width(h)+gap))
		}
	}
	fmt.Fprintln(out, b.String())

	b.Reset()
	for i := range headers {
		b.WriteString(muted.Render(strings.Repeat("─", widths[i])))
		if i < len(headers)-1 {
			b.WriteString(strings.Repeat(" ", gap))
		}
	}
	fmt.Fprintln(out, b.String())

	for _, row := range grid {
		b.Reset()
		for i, c := range row {
			b.WriteString(c.render())
			if i < len(row)-1 && i < len(widths) {
				b.WriteString(strings.Repeat(" ", widths[i]-lipgloss.Width(c.text)+gap))
			}
		}
		fmt.Fprintln(out, b.String())
	}
}

// emitStatusJSON writes the rows as indented JSON.
func emitStatusJSON(rows []statusRow) error {
	out := make([]statusJSONRow, 0, len(rows))
	for _, sr := range rows {
		j := sr.jsonRow()
		out = append(out, j)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// printAttentionSummary prints a one-line tally of what needs a human.
func printAttentionSummary(rows []statusRow) {
	var blocked, attention, done, disagree int
	for _, sr := range rows {
		if sr.row.State == "blocked" {
			blocked++
		}
		if fleet.NeedsAttention(sr.row.AgentState) {
			attention++
		} else if sr.row.Done {
			done++
		}
		if sr.checked && !sr.verdict.AgreesWith(sr.row.State) {
			disagree++
		}
	}
	if blocked == 0 && attention == 0 && done == 0 && disagree == 0 {
		return
	}
	var parts []string
	if blocked > 0 {
		parts = append(parts, fmt.Sprintf("%d blocked", blocked))
	}
	if attention > 0 {
		parts = append(parts, fmt.Sprintf("%d need you (!)", attention))
	}
	if done > 0 {
		parts = append(parts, fmt.Sprintf("%d done", done))
	}
	if disagree > 0 {
		parts = append(parts, fmt.Sprintf("%d pane/state disagreement(s)", disagree))
	}
	fmt.Fprintf(os.Stderr, "\nNeeds attention: %s\n", strings.Join(parts, ", "))
}

// stateCell renders the recorded state. "attention" and "done" take
// precedence over the underlying idle state, matching how windows are named
// (⏸ > ● > ! > ✓ > ○).
func stateCell(r fleet.Row) cell {
	switch {
	case r.State == "blocked":
		return cell{text: "blocked", style: cliRed()}
	case fleet.NeedsAttention(r.AgentState):
		return cell{text: "attention", style: cliOrange()}
	case r.Done:
		return cell{text: "done", style: cliGreen()}
	case r.State == "working":
		return cell{text: "working", style: cliAccent()}
	case r.State == "":
		return cell{text: "-", style: cliMuted()}
	default:
		return cell{text: r.State, style: cliMuted()}
	}
}

// renderState is the string form of stateCell, for the detail view.
func renderState(r fleet.Row) string {
	c := stateCell(r)
	return c.style.Render(c.text)
}

// paneCell shows the pane verdict, marked with "≠" when it contradicts the
// recorded state — the disagreement is the whole point of --verify.
func paneCell(sr statusRow) cell {
	if !sr.checked {
		return cell{text: "?", style: cliMuted()}
	}
	s := sr.verdict.String()
	if !sr.verdict.AgreesWith(sr.row.State) {
		return cell{text: "≠" + s, style: cliRed()}
	}
	return cell{text: s, style: cliMuted()}
}

func ctxCell(pct int) cell {
	if pct <= 0 {
		return cell{text: "-", style: cliMuted()}
	}
	s := fmt.Sprintf("%d%%", pct)
	if pct >= 80 {
		return cell{text: s, style: cliRed()}
	}
	return cell{text: s, style: cliMuted()}
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// truncateDisplay shortens to n runes, not n bytes.
//
// The package already has a byte-based truncate (dispatch.go), which is fine
// for the ASCII command strings it was written for but would split a
// multi-byte rune here: activity lines carry box-drawing characters, ellipses,
// and status glyphs straight from pane output.
func truncateDisplay(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return string(r[:n])
	}
	return string(r[:n-1]) + "…"
}

// RunStatusDetail prints everything known about one window.
func RunStatusDetail(window string, jsonOut bool) error {
	if host, ref, ok := parseHostRef(window); ok {
		return runRemoteDetail(os.Stdout, host, ref, jsonOut)
	}
	rows, groups, err := collectStatusRows(StatusOptions{Local: true})
	if err != nil {
		return err
	}
	tgt, err := resolveTarget(rows, loadSessionIndex(groups), window)
	if err != nil {
		return err
	}
	if tgt.closed != nil {
		return printClosedDetail(os.Stdout, *tgt.closed, jsonOut)
	}
	sr := tgt.row

	verdict, checked := verifyPane(sr.group.Session, sr.row.WindowID, sr.row.Harness)

	if jsonOut {
		sr.verdict, sr.checked = verdict, checked
		j := sr.jsonRow()
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(j)
	}

	hdr := cliHeaderStyle()
	muted := cliMuted()
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)

	line := func(k, v string) {
		if v == "" {
			v = "-"
		}
		fmt.Fprintf(w, "%s\t%s\n", muted.Render(k), v)
	}

	fmt.Fprintf(w, "%s\t%s\n", hdr.Render("SESSION"), linkWindow(sr.row.WindowID, cliAccent().Render(dashIfEmpty(sr.handle)))+cliAccent().Render("  "+firstNonEmpty(sr.label, sr.row.Name)))
	line("window", sr.row.WindowID)
	line("pane", sr.meta.MainPane)
	line("session name", sessionNameLine(sr.meta))
	line("tmux session", sr.group.Session)
	line("project", sr.group.Project)
	line("state", renderState(sr.row))
	if checked {
		v := verdict.String()
		if !verdict.AgreesWith(sr.row.State) {
			v = cliRed().Render(v + "  ← disagrees with recorded state; trust the pane")
		}
		line("pane says", v)
	}
	line("mode", sr.meta.Mode)
	if d := scheduledDetail(sr.meta); d != "" {
		line("scheduled", d)
	}
	if sr.meta.Backend != "" {
		line("backend", sr.meta.Backend+"  (not Anthropic)")
	}
	line("ticket", strings.TrimSpace(sr.meta.Ticket+" "+sr.meta.TicketTitle))
	line("branch", sr.meta.Branch)
	line("worktree", firstNonEmpty(sr.row.WorktreePath, sr.meta.WorktreeDir))
	line("work dir", sr.row.WorkDir)
	line("model", cliAbbreviateModel(sr.row.ModelName))
	if sr.row.ContextPct > 0 {
		line("context", fmt.Sprintf("%d%% (%d / %d tokens)", sr.row.ContextPct, sr.row.ContextTokens, sr.row.ContextWindow))
	}
	line("turns", fmt.Sprintf("%d", sr.row.TurnCount))
	if a := fleet.AttentionLine(sr.row.AgentState); a != "" {
		line("needs you", a)
	}

	// Parent attribution, with the trust rule made explicit rather than
	// silently dropping the field.
	if p := sr.meta.Parent(); p != "" {
		line("dispatched by", strings.TrimSpace(sr.parent+"  "+lookupWindowName(rows, p)))
	} else if sr.meta.SpawnedBy != "" {
		line("dispatched by", muted.Render(fmt.Sprintf(
			"- (recorded %s, but not trustworthy: bare-mode launch, see fleet.Meta.ParentTrusted)", sr.meta.SpawnedBy)))
	}

	line("session id", sr.meta.SessionID)
	line("log", sr.meta.LogPath)
	if !sr.meta.UpdatedAt.IsZero() {
		line("state written", fmtAge(time.Since(sr.meta.UpdatedAt)))
	}
	line("activity", fleet.ActivityLine(sr.row))

	if err := w.Flush(); err != nil {
		return err
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func lookupWindowName(rows []statusRow, windowID string) string {
	for _, sr := range rows {
		if sr.row.WindowID == windowID {
			return sr.row.Name
		}
	}
	return ""
}

// findWindow resolves a user-supplied window reference against the loaded
// rows. Accepts "@275", "275", or an agent/window name. Ambiguous names are an
// error rather than a silent first-match, because acting on the wrong window
// is exactly the failure this command exists to prevent.
func findWindow(rows []statusRow, want string) (statusRow, error) {
	if want == "" {
		return statusRow{}, fmt.Errorf("no window specified")
	}
	id := want
	if !strings.HasPrefix(id, "@") {
		id = "@" + id
	}
	// A remote row's window ID names the host's tmux, so an unqualified
	// reference never resolves to one (write homelab:@12 for that).
	for _, sr := range rows {
		if sr.group.Host == "" && sr.row.WindowID == id {
			return sr, nil
		}
	}

	var byName []statusRow
	for _, sr := range rows {
		if sr.group.Host == "" && sr.row.Name == want {
			byName = append(byName, sr)
		}
	}
	switch len(byName) {
	case 1:
		return byName[0], nil
	case 0:
		return statusRow{}, fmt.Errorf("%w %q (%s; `agentctl status` lists them)", errNoWindow, want, acceptedRefForms)
	default:
		var ids []string
		for _, sr := range byName {
			ids = append(ids, sr.row.WindowID+" in "+sr.group.Project)
		}
		return statusRow{}, fmt.Errorf("%q is ambiguous — matches %s; use a window ID", want, strings.Join(ids, ", "))
	}
}

// sessionNameLine is the Claude Code session name for the detail view: the
// current name, else the one requested at launch.
func sessionNameLine(m fleet.Meta) string {
	return firstNonEmpty(m.SessionName, m.RequestedSessionName)
}

// lastLines keeps the last n lines of text (n <= 0 keeps all).
func lastLines(text string, n int) string {
	if n <= 0 {
		return text
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) <= n {
		return text
	}
	return strings.Join(lines[len(lines)-n:], "\n")
}

// peekTail cleans captured pane text and keeps the last n lines. With cut
// (an explicit --lines) the Claude Code input footer goes first; Codex panes
// are left alone because their footer has no cheap cut.
func peekTail(text string, n int, cut bool, harnessName string) string {
	text = stripPanePadding(text)
	if cut && harnessName != "codex" {
		text = panestate.TrimInputFooter(text)
	}
	return lastLines(text, n)
}

// RunPeek prints a window's pane contents plus the derived verdict.
func RunPeek(window string, lines int, jsonOut bool) error {
	if host, ref, ok := parseHostRef(window); ok {
		return runRemotePeek(os.Stdout, host, ref, lines, jsonOut)
	}
	tgt, err := loadTarget(window)
	if err != nil {
		return err
	}
	if c := tgt.closed; c != nil {
		return fmt.Errorf("session %s %q is closed, so there is no pane to show; resume it with `agentctl resume %s`", c.Handle, c.Label, c.Handle)
	}
	sr := tgt.row
	// An explicit --lines asks for the conversation tail, so the input box,
	// statusline and mode line are cut first; the default view keeps them.
	explicit := lines > 0
	if lines <= 0 {
		lines = 40
	}

	// A pane of the window other than its agent pane (a side shell): show it
	// raw, with no agent-state verdict (ClassifyPane only describes agent
	// panes).
	if tgt.pane != "" && tgt.pane != sr.meta.MainPane {
		return peekSidePane(os.Stdout, sr, tgt.pane, lines, jsonOut)
	}

	text, err := tmux.CapturePane(sr.group.Session, sr.row.WindowID, lines)
	if err != nil {
		return fmt.Errorf("capturing pane for %s: %w", sr.row.WindowID, err)
	}
	verdict := fleet.ClassifyPaneFor(sr.row.Harness, text)
	prompts := fleet.InputBoxPromptCount(text)
	staged := fleet.StagedInput(text)
	// Classification above ran on the raw capture; the output drops statusline
	// padding and keeps the last `lines` lines (capture-pane -S reaches
	// scrollback, which Claude Code panes do not have, so it alone never
	// shortens the visible screen).
	text = peekTail(text, lines, explicit, sr.row.Harness)

	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			WindowID     string `json:"window_id"`
			Pane         string `json:"pane,omitempty"`
			Handle       string `json:"handle,omitempty"`
			Label        string `json:"label,omitempty"`
			Agent        string `json:"agent"`
			Session      string `json:"session"`
			Recorded     string `json:"recorded_state"`
			PaneVerdict  string `json:"pane_verdict"`
			Disagrees    bool   `json:"pane_disagrees"`
			PromptCount  int    `json:"prompt_count"`
			StagedInput  bool   `json:"staged_input"`
			PaneContents string `json:"pane_contents"`
		}{
			WindowID: sr.row.WindowID, Pane: sr.meta.MainPane, Handle: sr.handle, Label: sr.label, Agent: sr.row.Name, Session: sr.group.Session,
			Recorded: sr.row.State, PaneVerdict: verdict.String(),
			Disagrees:   !verdict.AgreesWith(sr.row.State),
			PromptCount: prompts, StagedInput: staged,
			PaneContents: text,
		})
	}

	muted := cliMuted()
	fmt.Printf("%s  %s  (%s)\n", linkWindow(sr.row.WindowID, cliAccent().Render(dashIfEmpty(sr.handle))), firstNonEmpty(sr.label, sr.row.Name), sr.group.Project)
	fmt.Printf("%s recorded=%s  pane=%s\n", muted.Render("state:"), dashIfEmpty(sr.row.State), verdict.String())
	if !verdict.AgreesWith(sr.row.State) {
		fmt.Println(cliRed().Render(
			"⚠️  pane and recorded state disagree — the pane is authoritative"))
	}
	if staged {
		fmt.Println(cliRed().Render(fmt.Sprintf(
			"⚠️  %d prompt lines — input is staged but unsubmitted (a send-keys delivery did not go through)", prompts)))
	}
	fmt.Println(muted.Render(strings.Repeat("─", 72)))
	fmt.Println(strings.TrimRight(text, "\n"))
	return nil
}

// capturePaneByIDFn captures one pane by ID; a seam for tests.
var capturePaneByIDFn = tmux.CapturePaneByID

// peekSidePane prints a non-agent pane of an agent window.
func peekSidePane(w io.Writer, sr statusRow, pane string, lines int, jsonOut bool) error {
	text, err := capturePaneByIDFn(pane, lines)
	if err != nil {
		return fmt.Errorf("capturing pane %s: %w", pane, err)
	}
	text = lastLines(stripPanePadding(text), lines)
	if jsonOut {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			WindowID     string `json:"window_id"`
			Pane         string `json:"pane"`
			Handle       string `json:"handle,omitempty"`
			Agent        string `json:"agent"`
			Session      string `json:"session"`
			PaneContents string `json:"pane_contents"`
		}{sr.row.WindowID, pane, sr.handle, sr.row.Name, sr.group.Session, text})
	}
	muted := cliMuted()
	fmt.Fprintf(w, "%s  pane %s of %s  (%s)\n", linkWindow(sr.row.WindowID, cliAccent().Render(dashIfEmpty(sr.handle))), pane, firstNonEmpty(sr.label, sr.row.Name), sr.group.Project)
	fmt.Fprintln(w, muted.Render(strings.Repeat("─", 72)))
	fmt.Fprintln(w, strings.TrimRight(text, "\n"))
	return nil
}

// stripPanePadding removes statusline right-align padding from captured pane
// text: U+2800 braille blanks (see statusline.padRune) and whitespace are
// trimmed from the start of each line, and lines left empty are dropped.
func stripPanePadding(text string) string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimLeftFunc(line, func(r rune) bool { return r == '\u2800' || unicode.IsSpace(r) })
		if strings.TrimSpace(line) == "" {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// whoamiSource is one way of answering "which window am I?", with the answer
// it gave and how much that answer can be trusted.
type whoamiSource struct {
	Name     string `json:"source"`
	Value    string `json:"value"`
	WindowID string `json:"window_id"`
	Trusted  bool   `json:"trusted"`
	Note     string `json:"note"`
}

// RunWhoami reports which tmux window the calling process belongs to,
// showing every resolution source side by side.
//
// This prints all sources rather than a single answer because they can
// disagree, and the disagreement is the useful output. A forked or background
// Claude session inherits AGENTCTL_SESSION_ID from the shell that launched it,
// so the "reliable" session-UUID lookup confidently returns the *parent's*
// window. AGENTCTL_WINDOW_ID is worse: launches unset it, but a process can
// still inherit one from a shell or an older build's session-global value
// (last-writer-wins, naming whichever window was created most recently).
// Only TMUX_PANE is set by tmux itself for the calling pane.
func RunWhoami(jsonOut bool) error {
	sources := whoamiSources()
	resolved := resolveWhoami(sources)
	nk := ""
	if resolved != "" {
		nk = whoamiNick(resolved)
	}

	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			Resolved  string         `json:"resolved_window_id"`
			Nick      string         `json:"nick,omitempty"`
			Agreement bool           `json:"sources_agree"`
			Sources   []whoamiSource `json:"sources"`
		}{resolved, nk, whoamiAgree(sources), sources})
	}

	if len(sources) == 0 {
		fmt.Println("Not running inside a tmux pane or an agentctl-managed window.")
		return nil
	}

	trusted := hasTrustedAnswer(sources)
	name := ""
	if nk != "" {
		name = " (" + nk + ")"
	}

	// Only state an identity as fact when a trusted source produced it.
	// Printing "you are: @274" from the session-global env var would be this
	// command reproducing the exact error it exists to catch.
	switch {
	case resolved == "":
		fmt.Printf("%s could not determine\n\n", cliHeaderStyle().Render("you are:"))
	case trusted:
		fmt.Printf("%s %s\n\n", cliHeaderStyle().Render("you are:"), cliAccent().Render(resolved+name))
	default:
		fmt.Printf("%s %s %s\n\n",
			cliHeaderStyle().Render("you are:"),
			cliRed().Render(resolved+name+" (UNVERIFIED)"),
			cliMuted().Render("— no trusted source; do not act on this without confirming"))
	}

	grid := make([][]cell, 0, len(sources))
	for _, s := range sources {
		mark, style := "?", cliMuted()
		if s.Trusted {
			mark, style = "✓", cliGreen()
		}
		grid = append(grid, []cell{
			{text: mark + " " + s.Name, style: style},
			{text: dashIfEmpty(s.WindowID), style: cliMuted(), window: s.WindowID},
			{text: s.Note, style: cliMuted()},
		})
	}
	printGrid(os.Stdout, []string{"SOURCE", "SAYS", "NOTE"}, grid)

	if !whoamiAgree(sources) {
		fmt.Fprintln(os.Stderr, cliRed().Render(
			"\n⚠️  sources disagree — at most one of them is right."))
	}
	if !trusted && resolved != "" {
		// Render each line separately: lipgloss pads a multi-line string to
		// the width of its widest line, which turns an embedded "\n" into a
		// block of trailing whitespace.
		fmt.Fprintln(os.Stderr)
		fmt.Fprintln(os.Stderr, cliRed().Render("⚠️  No trusted source. TMUX_PANE is unset, which happens in a"))
		fmt.Fprintln(os.Stderr, cliRed().Render("    background or forked session. Confirm by pane contents first:"))
		fmt.Fprintln(os.Stderr, cliMuted().Render(fmt.Sprintf("      agentctl status peek %s", resolved)))
		fmt.Fprintln(os.Stderr, cliMuted().Render("    …and look for your own last message in the output."))
	}
	return nil
}

// whoamiNick is the nick of a window of this project ("" when it has no
// record or none). A var for tests.
var whoamiNick = func(windowID string) string {
	ws, err := windowstate.Read(windowID)
	if err != nil {
		return ""
	}
	return nick.Of(ws.Nick, ws.SessionName)
}

// whoamiSources gathers every source that can name the calling window.
func whoamiSources() []whoamiSource {
	var sources []whoamiSource

	if pane := os.Getenv("TMUX_PANE"); pane != "" {
		sources = append(sources, whoamiSource{
			Name: "TMUX_PANE", Value: pane,
			WindowID: tmux.WindowIDForPane(pane), Trusted: true,
			Note: "set by tmux for this pane; authoritative when present",
		})
	}
	if sid := os.Getenv("AGENTCTL_SESSION_ID"); sid != "" {
		sources = append(sources, whoamiSource{
			Name: "AGENTCTL_SESSION_ID", Value: sid,
			WindowID: lookupWindowBySession(sid), Trusted: false,
			Note: "inherited by forked/background sessions — may name the PARENT window",
		})
	}
	if wid := os.Getenv("AGENTCTL_WINDOW_ID"); wid != "" {
		sources = append(sources, whoamiSource{
			Name: "AGENTCTL_WINDOW_ID", Value: wid, WindowID: wid, Trusted: false,
			Note: "inherited, not set by tmux — may name another window",
		})
	}
	return sources
}

// hasTrustedAnswer reports whether any source that resolved a window ID is one
// tmux itself set for this pane.
func hasTrustedAnswer(sources []whoamiSource) bool {
	for _, s := range sources {
		if s.Trusted && s.WindowID != "" {
			return true
		}
	}
	return false
}

// resolveWhoami picks the best available answer: the first trusted source,
// else the first source that produced any window ID at all.
func resolveWhoami(sources []whoamiSource) string {
	for _, s := range sources {
		if s.Trusted && s.WindowID != "" {
			return s.WindowID
		}
	}
	for _, s := range sources {
		if s.WindowID != "" {
			return s.WindowID
		}
	}
	return ""
}

// whoamiAgree reports whether every source that produced a window ID produced
// the same one.
func whoamiAgree(sources []whoamiSource) bool {
	seen := ""
	for _, s := range sources {
		if s.WindowID == "" {
			continue
		}
		if seen == "" {
			seen = s.WindowID
			continue
		}
		if seen != s.WindowID {
			return false
		}
	}
	return true
}

// lookupWindowBySession searches metadata captured for successfully listed
// sessions, including records without a matching live window.
func lookupWindowBySession(sessionID string) string {
	groups, err := fleet.Load()
	if err != nil {
		return ""
	}
	for _, g := range groups {
		for id, m := range g.SnapshotMeta() {
			if m.SessionID == sessionID {
				return id
			}
		}
	}
	return ""
}

// statusMode is the status table's MODE cell: "cron" for a window launched by
// `agentctl cron` (whose recorded mode is the dispatch kind it used), else
// the recorded launch mode.
func statusMode(m fleet.Meta) string {
	if m.ScheduledBy != "" {
		return "cron"
	}
	return m.Mode
}

// scheduledDetail is the status detail "scheduled" line: the cron job and its
// fire time, or "" for other windows (which skip the line).
func scheduledDetail(m fleet.Meta) string {
	if m.ScheduledBy == "" {
		return ""
	}
	if m.ScheduledAt.IsZero() {
		return m.ScheduledBy
	}
	return m.ScheduledBy + "  fired " + m.ScheduledAt.Local().Format("Mon 2 Jan 15:04")
}
