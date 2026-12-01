package tui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/theme"
	"github.com/blsmth/agentctl/internal/tmux"
)

// HubStatusModel is `agentctl hub-status`, the hub's status pane above the
// live viewer (see fleet_status.go): one state-first line that follows the hub
// selection file. Left to right: the state as a reverse-video pill with its
// age, the role and title, one middle slot (the needs-you line in bold when the
// row needs the human, else the recap's first sentence, dim) and, at the right
// edge, the facts (ticket, PR with its CI chip and latest review verdict, parent,
// sub-agent dots, ...). The PR and ticket facts are click targets that open in
// the browser. When the line is short the middle slot goes first, then the facts
// (whole segments), and the title last. It never wraps. Project, sparkline and a
// background tint are not drawn; nor are model, context, cost, length, branch or
// account, which the viewer's statusline shows. It takes no input: focus, a key
// or a click elsewhere hands focus to the viewer below, which is where typing
// belongs. A status block from an older hub (no Version) gets a plain one-line
// layout.
type HubStatusModel struct {
	read        func() (HubSelection, error)
	focusViewer func() error
	// lookupVerdict is the PR's latest review verdict ("" for none).
	lookupVerdict func(pr int, repo string) string

	sel     HubSelection
	readErr bool

	width, height int
	reload        *reloader

	ci  *hubCICache // CI result per PR
	now func() time.Time
}

// hubLinkSpan is a clickable stretch of the pane: columns [x0, x1) of line y
// open url.
type hubLinkSpan struct {
	y, x0, x1 int
	url       string
}

// hubStatusTickInterval is how often the status pane re-reads the selection
// file: fast enough that it keeps up with the hub cursor, and the read is
// one small file.
const hubStatusTickInterval = 250 * time.Millisecond

type hubStatusTickMsg struct{}

// NewHubStatusModel creates the status pane model reading the published hub
// selection.
func NewHubStatusModel() HubStatusModel {
	return HubStatusModel{
		read:        readPublishedHubSelection,
		focusViewer: tmux.FocusViewerPane,

		lookupVerdict: latestVerdict,
		width:         80,
		height:        fleetStatusRows,
		reload:        newReloader("hub-status", "hub-status"),
		ci:            newHubCICache(),
		now:           time.Now,
	}
}

// Reexec reports whether the pane quit because the binary changed; the
// caller execs the new image after the program returns.
func (m HubStatusModel) Reexec() bool { return m.reload.triggered() }

// WithoutReload disables hot reload after a failed exec.
func (m HubStatusModel) WithoutReload() HubStatusModel { m.reload.disable(); return m }

func hubStatusTick() tea.Cmd {
	return tea.Tick(hubStatusTickInterval, func(time.Time) tea.Msg { return hubStatusTickMsg{} })
}

// Init reads the selection at once and starts the poll.
func (m HubStatusModel) Init() tea.Cmd {
	return func() tea.Msg { return hubStatusTickMsg{} }
}

// Update handles size, poll, and input (handed to the viewer).
func (m HubStatusModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case hubStatusTickMsg:
		if m.reload.due() {
			return m, tea.Quit
		}
		refreshThemeIfChanged()
		m.poll()
		return m, tea.Batch(hubStatusTick(), m.liveRefresh())
	case hubCIMsg:
		m.ci.store(msg, m.clock())
	case tea.MouseClickMsg:
		if url := m.linkAt(msg.X, msg.Y, msg.Button); url != "" {
			return m, func() tea.Msg { _ = openURL(url); return nil }
		}
		return m.handToViewer()
	case tea.KeyPressMsg, tea.FocusMsg:
		return m.handToViewer()
	}
	return m, nil
}

// handToViewer moves focus to the viewer pane below.
func (m HubStatusModel) handToViewer() (tea.Model, tea.Cmd) {
	if m.focusViewer == nil {
		return m, nil
	}
	focus := m.focusViewer
	return m, func() tea.Msg { _ = focus(); return nil }
}

// linkAt is the URL of the link a left click at (x, y) lands on, or "".
func (m HubStatusModel) linkAt(x, y int, b tea.MouseButton) string {
	if b != tea.MouseLeft {
		return ""
	}
	_, spans := renderHubStatusLayout(m.withLive(), m.readErr, m.width, m.height, time.Now())
	for _, sp := range spans {
		if y == sp.y && x >= sp.x0 && x < sp.x1 {
			return sp.url
		}
	}
	return ""
}

// poll re-reads the selection; an unreadable file shows the placeholder.
func (m *HubStatusModel) poll() {
	sel, err := m.read()
	m.readErr = err != nil
	if err != nil || !sel.valid() {
		closed := sel.Closed
		sel = HubSelection{}
		if err == nil {
			sel.Closed = closed
		}
	}
	// Without a PR URL the repo is unknown, and a PR number alone could
	// belong to another repo's review: show no verdict then.
	if st := sel.Status; st != nil {
		st.Verdict = ""
	}
	if st := sel.Status; st != nil && st.PRNumber > 0 && m.lookupVerdict != nil {
		if repo := prURLRepoSlug(st.PRURL); repo != "" {
			st.Verdict = m.lookupVerdict(st.PRNumber, repo)
		}
	}
	m.sel = sel
}

// View renders the pane.
func (m HubStatusModel) View() tea.View {
	v := tea.NewView(renderHubStatus(m.withLive(), m.readErr, m.width, m.height, time.Now()))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.ReportFocus = true // focus arriving here (pane navigation) moves on to the viewer
	return v
}

// renderHubStatus lays sel's status out in exactly h lines of at most w
// columns (see hubStatusLines); now ages the state and session length. With
// no agent selected it is one muted placeholder line. Every line is padded to
// w columns and, when the theme has a surface colour, drawn on it.
func renderHubStatus(sel HubSelection, readErr bool, w, h int, now time.Time) string {
	out, _ := renderHubStatusLayout(sel, readErr, w, h, now)
	return out
}

// renderHubStatusLayout is renderHubStatus plus the clickable spans, in the
// columns they were drawn at.
func renderHubStatusLayout(sel HubSelection, readErr bool, w, h int, now time.Time) (string, []hubLinkSpan) {
	if w <= 0 || h <= 0 {
		return "", nil
	}
	var lines []string
	var spans []hubLinkSpan
	if st := sel.Status; st != nil && sel.valid() {
		lines, spans = hubStatusLayout(st, w, h, now)
	} else if c := sel.Closed; c != nil {
		lines = []string{hubClosedLine(c, w, now)}
	} else {
		lines = []string{hubStatusDim.Render(" " + truncateToWidth(followPlaceholderText(readErr, false), w-1))}
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	return renderHubStatusLines(lines, spans, w, h)
}

// renderHubStatusLines clips lines to h rows of w columns and pads them, and
// drops spans on clipped rows.
func renderHubStatusLines(lines []string, spans []hubLinkSpan, w, h int) (string, []hubLinkSpan) {
	if len(lines) > h {
		lines = lines[:h]
	}
	for i, l := range lines {
		lines[i] = hubStatusPad(ansi.Truncate(l, w, ""), w)
	}
	for len(lines) < h {
		lines = append(lines, hubStatusPad("", w))
	}
	var kept []hubLinkSpan
	for _, sp := range spans {
		if sp.y < h {
			kept = append(kept, sp)
		}
	}
	return strings.Join(lines, "\n"), kept
}

// hubStatusMinContrast is the WCAG contrast ratio secondary text must reach
// against the theme's base colour.
const hubStatusMinContrast = 4.5

// hubStatusDimColor is the secondary text colour for theme t: the midpoint of
// subtle and text when it reads on the base colour, else the full text colour.
func hubStatusDimColor(t theme.Theme) string {
	bg := t.Base
	mid := midColor(t.Subtle, t.Text)
	if c, ok := contrastRatio(mid, bg); !ok || c >= hubStatusMinContrast {
		return mid
	}
	return t.Text
}

// contrastRatio is the WCAG contrast ratio of two #rrggbb colours.
func contrastRatio(a, b string) (float64, bool) {
	la, ok1 := relLuminance(a)
	lb, ok2 := relLuminance(b)
	if !ok1 || !ok2 {
		return 0, false
	}
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05), true
}

func relLuminance(c string) (float64, bool) {
	if len(c) != 7 || c[0] != '#' {
		return 0, false
	}
	v, err := strconv.ParseInt(c[1:], 16, 32)
	if err != nil {
		return 0, false
	}
	lin := func(x int64) float64 {
		f := float64(x) / 255
		if f <= 0.03928 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(v>>16&0xff) + 0.7152*lin(v>>8&0xff) + 0.0722*lin(v&0xff), true
}

// hubStatusPad pads line to w display columns.
func hubStatusPad(line string, w int) string {
	if pad := w - ansi.StringWidth(line); pad > 0 {
		line += strings.Repeat(" ", pad)
	}
	return line
}

// hubStatusLines renders a selected row's status as the pane's rows: one
// state-first line (see hubStatusLayout), then blank rows if the pane is
// taller than that.
func hubStatusLines(st *hubStatus, w, h int, now time.Time) []string {
	lines, _ := hubStatusLayout(st, w, h, now)
	return lines
}

// hubStatusGap separates the line's slots.
const hubStatusGap = 2

// hubStatusMidMin is the least width the middle slot gets; below it the slot
// is dropped rather than shown as a stub.
const hubStatusMidMin = 12

// hubStatusNeedsMin is the least width a needs-you reason gets.
const hubStatusNeedsMin = 8

// hubStatusLayout is hubStatusLines plus the clickable spans of the facts. The
// pane is one line, left to right: the state pill with its age, "role · title"
// (the title in bold), a middle slot (the needs-you text in bold when the row
// needs the human, else the recap's first sentence, dim) and the facts (ticket,
// PR with CI chip and verdict, ...) at the right edge. When the line is short
// the middle slot goes first, then the facts (whole segments, then all of
// them), and the title last, which is cut with an ellipsis. The line never
// wraps. Every span is on row 0.
func hubStatusLayout(st *hubStatus, w, h int, now time.Time) ([]string, []hubLinkSpan) {
	if h <= 0 {
		return nil, nil
	}
	var line string
	var spans []hubLinkSpan
	if st.Version < hubStatusVersion {
		line = hubStatusLineLegacy(st, w)
	} else {
		line, spans = hubStatusLine(st, w, now)
	}
	return append([]string{line}, make([]string, h-1)...), spans
}

// hubStatusLine is the one line for a current status block.
func hubStatusLine(st *hubStatus, w int, now time.Time) (string, []hubLinkSpan) {
	avail := w - 1 // one column of right margin
	if avail <= 0 {
		return "", nil
	}
	pill, pillW := hubStatusPill(st, avail, now)
	head := pill + " "
	headW := pillW + 1
	if st.Role != "" {
		head += hubStatusDim.Render(st.Role + " · ")
		headW += lipgloss.Width(st.Role) + 3
	}
	titleW := lipgloss.Width(st.Title)
	rest := avail - headW - titleW // room beside the whole title
	if rest < 0 {
		title := renderRecapTitle(truncateToWidth(st.Title, max(avail-headW, 0)), fleetRecapWorkingStyle.Bold(true))
		return head + title, nil
	}
	title := renderRecapTitle(st.Title, fleetRecapWorkingStyle.Bold(true))

	// A needs-you reason is sized first, to its full width, and the facts get
	// what is left; the recap goes last, in what the facts leave. Facts are
	// whole segments only: a footer that had to be cut is dropped.
	var (
		mid, facts   string
		midW, factsW int
		factSpans    []footSpan
	)
	if needs := hubStatusNeeds(st, 1000); needs != "" {
		if room := rest - hubStatusGap; room >= hubStatusNeedsMin {
			mid = hubStatusNeeds(st, room)
			midW = lipgloss.Width(mid)
			rest -= midW + hubStatusGap
		}
		facts, factSpans, factsW = hubStatusFactsFit(st, rest-hubStatusGap, now)
	} else {
		facts, factSpans, factsW = hubStatusFactsFit(st, rest-hubStatusGap, now)
		room := rest
		if factsW > 0 {
			room -= factsW + hubStatusGap
		}
		if room-hubStatusGap >= hubStatusMidMin {
			mid, midW = hubStatusMiddle(st, room-hubStatusGap, false, now)
		}
	}
	line := head + title
	used := headW + titleW
	if midW > 0 {
		line += strings.Repeat(" ", hubStatusGap) + mid
		used += hubStatusGap + midW
	}
	var spans []hubLinkSpan
	if factsW > 0 {
		x := avail - factsW
		line += strings.Repeat(" ", max(x-used, 0)) + facts
		for _, sp := range factSpans {
			spans = append(spans, hubLinkSpan{y: 0, x0: x + sp.x0, x1: x + sp.x1, url: sp.url})
		}
	}
	return line, spans
}

// hubStatusFactsFit is the facts footer in at most tw columns, with its
// width: "" when there are none or they do not fit without cutting a segment.
func hubStatusFactsFit(st *hubStatus, tw int, now time.Time) (string, []footSpan, int) {
	if tw <= 0 {
		return "", nil, 0
	}
	line, spans, cut := hubStatusFooterCut(st, tw, now)
	if line == "" || cut {
		return "", nil, 0
	}
	return line, spans, lipgloss.Width(line)
}

// hubStatusMiddle is the middle slot in at most tw columns, and its width: the
// needs-you text (bold) when the row has one, else the first sentence of the
// body text (the recap less a title it repeats), dim. "" when there is nothing.
func hubStatusMiddle(st *hubStatus, tw int, titleCut bool, now time.Time) (string, int) {
	if needs := hubStatusNeeds(st, tw); needs != "" {
		return needs, lipgloss.Width(needs)
	}
	text, _ := hubStatusBody(st, titleCut, now)
	text = flattenInline(text)
	if first := fleet.FirstSentence(text); first != "" && strings.HasPrefix(text, first) {
		text = first
	}
	if text == "" {
		return "", 0
	}
	out := hubStatusDim.Render(truncateToWidth(text, tw))
	return out, lipgloss.Width(out)
}

// hubStatusPill is the state as a reverse-video pill (glyph and state word, in
// the state colour) with its age after it, and its width. It starts as wide as
// possible and shrinks (drops the state word, then the age) until the row's text
// keeps some room beside it in tw columns; the pill itself is never dropped. A
// row with no state gets its glyph alone.
func hubStatusPill(st *hubStatus, tw int, now time.Time) (string, int) {
	gs := hubStatusGlyphStyle(st.Glyph)
	if st.State == "" {
		return gs.Render(st.Glyph), lipgloss.Width(st.Glyph)
	}
	age := ""
	if !st.StateSince.IsZero() {
		age = fleet.CompactAge(now.Sub(st.StateSince))
	}
	ageStyle := hubStatusAgeStyle(st, now)
	type variant struct{ word, age bool }
	var out string
	var outW int
	for _, v := range []variant{{true, true}, {false, true}, {false, false}} {
		body := " " + st.Glyph + " "
		if v.word {
			body = " " + st.Glyph + " " + strings.ToUpper(st.State) + " "
		}
		out = gs.Bold(true).Reverse(true).Render(body)
		outW = lipgloss.Width(body)
		if v.age && age != "" {
			out += " " + ageStyle.Render(age)
			outW += 1 + lipgloss.Width(age)
		}
		if tw-outW-hubStatusGap >= fleetMinRecapWidth {
			break
		}
	}
	return out, outW
}

// hubStatusBody is the main-line text: the recap (less its first sentence when
// that is the title) in the normal text colour; with no recap, "Waiting on you
// since ..." for a row waiting on the human, else the Note, if any. Never
// invented filler.
func hubStatusBody(st *hubStatus, titleCut bool, now time.Time) (string, lipgloss.Style) {
	text := st.Detail.Recap
	if st.Detail.RecapIsActivity {
		text = "" // never the activity line, even from an older hub's file
	}
	if st.TitleFromRecap && !titleCut && text != "" {
		// The title is the recap's first sentence: don't print it twice.
		if text = afterFirstSentence(text); text == "" {
			return "", fleetRecapWorkingStyle
		}
	}
	if text != "" {
		return text, fleetRecapWorkingStyle
	}
	if (st.State == "your turn" || st.State == "idle") && !st.StateSince.IsZero() {
		return "Waiting on you since " + hubStatusSinceText(st.StateSince, now), fleetRecapWorkingStyle
	}
	return st.Note, fleetActivityStyle
}

// hubStatusSinceText is when a state began, as the human reads it: the clock
// time today ("15:04"), "yesterday 04:10", or the date for anything older. It
// is read in now's location.
func hubStatusSinceText(since, now time.Time) string {
	since = since.In(now.Location())
	day := func(t time.Time) time.Time {
		y, m, d := t.Date()
		return time.Date(y, m, d, 12, 0, 0, 0, t.Location())
	}
	switch days := int(day(now).Sub(day(since)).Round(24*time.Hour).Hours() / 24); {
	case days <= 0:
		return since.Format("15:04")
	case days == 1:
		return "yesterday " + since.Format("15:04")
	case since.Year() == now.Year():
		return since.Format("Jan 2")
	}
	return since.Format("Jan 2, 2006")
}

// afterFirstSentence is s without its leading sentence (the one
// fleet.FirstSentence returns, which becomes an untitled row's title), with
// whitespace collapsed; "" when that sentence is all there is.
func afterFirstSentence(s string) string {
	flat := strings.Join(strings.Fields(s), " ")
	first := fleet.FirstSentence(flat)
	if first == "" || !strings.HasPrefix(flat, first) {
		return flat
	}
	return strings.TrimLeft(flat[len(first):], ".!? ")
}

// hubStatusNeeds is the "▸ <tool>  <detail>" line, in bold: for a
// blocked row with a pending tool, else for a specific attention reason ("" for
// neither: a blocked row with nothing pending just says blocked). The detail
// is untrusted: flattened to one line, escape sequences and control characters
// removed, then end-truncated by display width.
func hubStatusNeeds(st *hubStatus, tw int) string {
	const label = "▸ "
	if st.State == "blocked" && st.PendingTool != "" {
		head := label + fleet.PendingLabel(st.PendingTool)
		out := fleetBlockedStyle.Bold(true).Render(truncateToWidth(head, tw))
		if rest := tw - lipgloss.Width(head) - 2; rest > 0 {
			if detail := flattenInline(st.PendingToolDetail); detail != "" {
				out += "  " + fleetRecapWorkingStyle.Bold(true).Render(truncateToWidth(detail, rest))
			}
		}
		return out
	}
	if att := flattenInline(st.Attention); att != "" {
		return fleetAttentionStyle.Render(truncateToWidth(label+att, tw))
	}
	return ""
}

// flattenInline makes untrusted text one plain line: ANSI sequences and
// control characters gone, runs of whitespace collapsed.
func flattenInline(s string) string {
	s = ansi.Strip(s)
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// hubStatusAgeStyle is the age's style: dim, except that a row that has sat
// in a waiting state (anything but working) for an hour or more escalates to
// the attention colour.
func hubStatusAgeStyle(st *hubStatus, now time.Time) lipgloss.Style {
	if st.State != "working" && !st.StateSince.IsZero() && now.Sub(st.StateSince) >= time.Hour {
		return fleetAttentionStyle
	}
	return hubStatusDim
}

// hubStatusLineLegacy lays out a status block from an older hub (no facts,
// no state word) as one line: glyph, role, title, then the recap's first
// sentence or the note, dim, when there is room.
func hubStatusLineLegacy(st *hubStatus, w int) string {
	left := hubStatusGlyphStyle(st.Glyph).Render(st.Glyph) + " "
	if st.Role != "" {
		left += hubStatusDim.Render(st.Role + " · ")
	}
	avail := w - 1 // one column of right margin
	room := avail - lipgloss.Width(left)
	title := truncateToWidth(st.Title, max(room, 0))
	line := left + renderRecapTitle(title, fleetRecapWorkingStyle.Bold(true))
	room -= lipgloss.Width(title) + hubStatusGap
	text := st.Note
	if r := st.Detail.Recap; r != "" && !st.Detail.RecapIsActivity {
		text = flattenInline(r)
		if first := fleet.FirstSentence(text); first != "" && strings.HasPrefix(text, first) {
			text = first
		}
	}
	if text != "" && room >= hubStatusMidMin {
		line += strings.Repeat(" ", hubStatusGap) + hubStatusDim.Render(truncateToWidth(text, room))
	}
	return line
}

// hubStatusGlyphStyle is the style rowGlyph gives glyph.
func hubStatusGlyphStyle(glyph string) lipgloss.Style {
	switch glyph {
	case "⏸":
		return fleetBlockedStyle
	case "●":
		return fleetWorkingStyle
	case "✓":
		return fleetDoneStyle
	case fleet.WaitingGlyph:
		return fleetWaitingStyle()
	case fleet.AttentionGlyph:
		return fleetAttentionStyle
	case "○":
		return fleetIdleStyle
	}
	return hubStatusDim
}

// hubClosedLine is the status pane's line for a selected closed row, shaped
// like the live line (state badge, title, extra): "✓ CLOSED 14m  <title>
// <agent>". The badge is dim and never truncates; the title is cut first (to
// at least 12 columns), then the agent is dropped.
func hubClosedLine(c *hubClosed, w int, now time.Time) string {
	glyph := "○"
	if c.Done {
		glyph = "✓"
	}
	badge := fmt.Sprintf(" %s CLOSED %3s", glyph, closedAge(now, c.At))
	room := w - lipgloss.Width(badge) - 2
	if room < 1 {
		return hubStatusDim.Render(truncateToWidth(badge, w))
	}
	title := c.Title
	agent := ""
	if c.Agent != "" {
		agent = "  " + c.Agent
	}
	if lipgloss.Width(title)+lipgloss.Width(agent) > room {
		if t := room - lipgloss.Width(agent); t >= 12 {
			title = truncateToWidth(title, t)
		} else {
			agent = ""
			title = truncateToWidth(title, room)
		}
	}
	return hubStatusDim.Render(badge) + "  " + title + hubStatusDim.Render(agent)
}
