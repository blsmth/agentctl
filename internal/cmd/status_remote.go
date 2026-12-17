package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
)

// Seams for the paired remote hosts (internal/hosts); tests replace them.
var (
	// remoteGroupsFn is the hosts' groups, merged after this machine's.
	remoteGroupsFn = hosts.RemoteGroups
	// hostNamesFn lists the paired host names (host-qualified refs).
	hostNamesFn = func() []string {
		store, err := hosts.DefaultStore()
		if err != nil {
			return nil
		}
		return store.Names()
	}
	// hostControllerIDsFn maps each host to this machine's controller ID on
	// it (`status --children` matches remote_parent against it).
	hostControllerIDsFn = func() map[string]string {
		out := map[string]string{}
		store, err := hosts.DefaultStore()
		if err != nil {
			return out
		}
		list, _ := store.List()
		for _, h := range list {
			out[h.Name] = h.ControllerID
		}
		return out
	}
	// remoteClientFn is the API client for a paired host.
	remoteClientFn = func(name string) (remoteAPI, error) {
		store, err := hosts.DefaultStore()
		if err != nil {
			return nil, err
		}
		h, err := store.Load(name)
		if err != nil {
			return nil, err
		}
		return hosts.NewClient(h)
	}
	// statusNow and statusTZ format the "unreachable since" notes.
	statusNow = time.Now
	statusTZ  = time.Local
)

// remoteAPI is the part of hosts.Client the status commands use.
type remoteAPI interface {
	Do(ctx context.Context, method, path string, in, out any) error
}

// remoteTimeout bounds one call to a host from `status`.
const remoteTimeout = 10 * time.Second

// parseHostRef splits a host-qualified reference (homelab:@12). Only a
// prefix naming a paired host counts.
func parseHostRef(ref string) (host, rest string, ok bool) {
	if !strings.Contains(ref, ":") {
		return "", ref, false // no prefix: skip reading the host records
	}
	// <prefix>:@N.%P is the location ListAgents prints, a local tmux target
	// even when a tmux session shares a host's name.
	if _, r, _ := strings.Cut(strings.TrimSpace(ref), ":"); windowPaneRef.MatchString(r) {
		return "", ref, false
	}
	return hosts.ParseRef(strings.TrimSpace(ref), hostNamesFn())
}

// localGroups is groups without the remote hosts' (the handle index and
// every local action resolve against these only).
func localGroups(groups []fleet.Group) []fleet.Group {
	out := make([]fleet.Group, 0, len(groups))
	for _, g := range groups {
		if g.Host == "" {
			out = append(out, g)
		}
	}
	return out
}

// remoteStatusRows builds the status rows of a remote group: the host's own
// handle and label, host-qualified, and no local metadata.
func remoteStatusRows(g fleet.Group, wantState string) []statusRow {
	var out []statusRow
	for _, r := range g.Rows {
		if !stateMatches(r, wantState) {
			continue
		}
		sr := statusRow{row: r, group: g, label: fleet.Label(r, fleet.Scope{})}
		if w := r.Remote; w != nil {
			sr.meta = fleet.Meta{WindowID: w.WindowID, Mode: w.Mode}
			if w.Handle != "" {
				sr.handle = g.Host + ":" + w.Handle
			}
		}
		if sr.handle == "" {
			sr.handle = g.Host + ":" + r.WindowID
		}
		out = append(out, sr)
	}
	return out
}

// groupLabel is the SESSION cell: the project, after its host for a remote
// group ("homelab · agentctl").
func groupLabel(g fleet.Group) string {
	if g.Host == "" {
		return g.Project
	}
	if g.Project == "" {
		return g.Host
	}
	return g.Host + " · " + g.Project
}

// localWindow is the window a row's ID cell links to: none for a remote row,
// whose window ID is the host's.
func localWindow(sr statusRow) string {
	if sr.group.Host != "" {
		return ""
	}
	return sr.row.WindowID
}

// dimCells mutes every cell of a row.
func dimCells(c []cell) []cell {
	for i := range c {
		c[i].style = cliMuted()
	}
	return c
}

// hostNotes are the lines under the table for each host whose rows are not
// current, in the order the groups list them.
func hostNotes(groups []fleet.Group, now time.Time) []string {
	var notes []string
	seen := map[string]bool{}
	for _, g := range groups {
		if g.Host == "" || g.HostState == nil || seen[g.Host] {
			continue
		}
		seen[g.Host] = true
		hasRows := false
		for _, h := range groups {
			if h.Host == g.Host && len(h.Rows) > 0 {
				hasRows = true
				break
			}
		}
		notes = append(notes, hostNote(g.Host, *g.HostState, hasRows, now))
	}
	return notes
}

// hostNote says why a host's rows are not current: "homelab unreachable since
// 14:02 (last known rows)".
func hostNote(host string, hs fleet.HostState, hasRows bool, now time.Time) string {
	var b strings.Builder
	switch {
	case hs.Revoked:
		b.WriteString(host + " refused this machine's credential")
	case hs.Connected:
		b.WriteString(host + ": no update")
	default:
		b.WriteString(host + " unreachable")
	}
	if !hs.Since.IsZero() {
		b.WriteString(" since " + noteTime(hs.Since, now))
	}
	if hasRows {
		b.WriteString(" (last known rows)")
	}
	switch {
	case hs.Revoked:
		b.WriteString("; pair it again with `agentctl host add`")
	case !hs.Connected && hs.Error != "":
		b.WriteString(": " + truncateDisplay(hs.Error, 80))
	}
	return b.String()
}

// noteTime is t as a clock time, with the date when it is not today.
func noteTime(t, now time.Time) string {
	t, now = t.In(statusTZ), now.In(statusTZ)
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	return t.Format("Mon 2 Jan 15:04")
}

// printHostNotes prints the host notes, muted, after a blank line.
func printHostNotes(out io.Writer, notes []string) {
	if len(notes) == 0 {
		return
	}
	fmt.Fprintln(out)
	for _, n := range notes {
		fmt.Fprintln(out, cliMuted().Render(n))
	}
}

// resolveRemote finds ref ("@12", "12", a handle prefix or an agent name)
// among host's last known rows.
func resolveRemote(host, ref string) (fleet.Group, fleet.Row, error) {
	var groups []fleet.Group
	for _, g := range remoteGroupsFn() {
		if g.Host == host {
			groups = append(groups, g)
		}
	}
	type hit struct {
		g fleet.Group
		r fleet.Row
	}
	match := func(f func(fleet.Row) bool) []hit {
		var out []hit
		for _, g := range groups {
			for _, r := range g.Rows {
				if f(r) {
					out = append(out, hit{g, r})
				}
			}
		}
		return out
	}
	id := ref
	if !strings.HasPrefix(id, "@") {
		id = "@" + id
	}
	var hits []hit
	if strings.HasPrefix(ref, "@") || isDigits(ref) {
		hits = match(func(r fleet.Row) bool { return r.WindowID == id })
	}
	if len(hits) == 0 && handleLike(ref) {
		hits = match(func(r fleet.Row) bool {
			return r.Remote != nil && r.Remote.Handle != "" && strings.HasPrefix(r.Remote.Handle, strings.ToLower(ref))
		})
	}
	if len(hits) == 0 {
		hits = match(func(r fleet.Row) bool { return r.Name == ref })
	}
	switch len(hits) {
	case 1:
		return hits[0].g, hits[0].r, nil
	case 0:
		return fleet.Group{}, fleet.Row{}, fmt.Errorf("no window %s on %s (try `agentctl status`)", ref, host)
	}
	var ids []string
	for _, h := range hits {
		ids = append(ids, host+":"+h.r.WindowID+" in "+h.g.Project)
	}
	return fleet.Group{}, fleet.Row{}, fmt.Errorf("%s:%s is ambiguous — matches %s; use a window ID", host, ref, strings.Join(ids, ", "))
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	_, err := strconv.Atoi(s)
	return err == nil
}

// windowPath is the host API path of a window, plus suffix.
func windowPath(session, windowID, suffix string) string {
	return "/v1/sessions/" + url.PathEscape(session) + "/windows/" + url.PathEscape(strings.TrimPrefix(windowID, "@")) + suffix
}

// remoteWindowBody is the host's GET /v1/sessions/{s}/windows/{w} answer.
type remoteWindowBody struct {
	fleet.Window
	Detail struct {
		Summary      string  `json:"summary"`
		LastActivity string  `json:"last_activity"`
		Model        string  `json:"model"`
		CostUSD      float64 `json:"cost_usd"`
		Title        string  `json:"title"`
		Task         string  `json:"task"`
	} `json:"detail"`
}

// runRemoteDetail prints a remote window's detail, fetched from its host.
func runRemoteDetail(out io.Writer, host, ref string, jsonOut bool) error {
	g, r, err := resolveRemote(host, ref)
	if err != nil {
		return err
	}
	c, err := remoteClientFn(host)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	defer cancel()
	var raw json.RawMessage
	if err := c.Do(ctx, http.MethodGet, windowPath(g.Session, r.WindowID, ""), nil, &raw); err != nil {
		return fmt.Errorf("%s: %w", host, err)
	}
	if jsonOut {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return fmt.Errorf("%s: decoding the window: %w", host, err)
		}
		m["host"] = host
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(m)
	}
	var b remoteWindowBody
	if err := json.Unmarshal(raw, &b); err != nil {
		return fmt.Errorf("%s: decoding the window: %w", host, err)
	}
	hosts.CleanStrings(&b) // the host and its agents are untrusted text
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	muted := cliMuted()
	line := func(k, v string) {
		if v == "" {
			v = "-"
		}
		fmt.Fprintf(w, "%s\t%s\n", muted.Render(k), v)
	}
	handle := host + ":" + firstNonEmpty(b.Handle, strings.TrimPrefix(b.WindowID, "@"))
	fmt.Fprintf(w, "%s\t%s\n", cliHeaderStyle().Render("SESSION"), cliAccent().Render(handle+"  "+firstNonEmpty(b.Label, b.Agent)))
	line("host", host)
	line("window", b.WindowID)
	line("tmux session", b.Session)
	line("project", b.Project)
	line("state", renderState(fleet.RowFromWindow(b.Window)))
	line("mode", b.Mode)
	line("ticket", strings.TrimSpace(b.Ticket+" "+b.Detail.Title))
	line("branch", b.Branch)
	line("worktree", b.WorktreePath)
	line("model", cliAbbreviateModel(firstNonEmpty(b.Model, b.Detail.Model)))
	if b.ContextPct > 0 {
		line("context", fmt.Sprintf("%d%%", b.ContextPct))
	}
	if b.AttentionDetail != "" {
		line("needs you", b.AttentionDetail)
	}
	if rp := b.RemoteParent; rp.Window != "" {
		line("dispatched from", strings.TrimSpace(rp.Agent+" "+rp.Window+" (this machine)"))
	} else if b.Parent != "" {
		line("dispatched by", host+":"+b.Parent)
	}
	line("pr", b.PRURL)
	line("summary", firstNonEmpty(b.Detail.Summary, b.Recap))
	line("activity", b.Activity)
	if g.HostState != nil {
		line("note", hostNote(host, *g.HostState, true, statusNow()))
	}
	return w.Flush()
}

// remotePaneBody is the host's GET …/pane answer.
type remotePaneBody struct {
	Text    string `json:"text"`
	Verdict string `json:"verdict"`
}

// runRemotePeek prints a remote window's pane, fetched from its host.
func runRemotePeek(out io.Writer, host, ref string, lines int, jsonOut bool) error {
	g, r, err := resolveRemote(host, ref)
	if err != nil {
		return err
	}
	if lines <= 0 {
		lines = 40
	}
	c, err := remoteClientFn(host)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	defer cancel()
	var p remotePaneBody
	if err := c.Do(ctx, http.MethodGet, windowPath(g.Session, r.WindowID, "/pane?lines="+strconv.Itoa(lines)), nil, &p); err != nil {
		return fmt.Errorf("%s: %w", host, err)
	}
	text := hosts.CleanText(p.Text)
	verdict := fleet.ClassifyPaneFor(r.Harness, text)
	prompts := fleet.InputBoxPromptCount(text)
	staged := fleet.StagedInput(text)
	text = stripPanePadding(text)
	handle := ""
	if r.Remote != nil && r.Remote.Handle != "" {
		handle = host + ":" + r.Remote.Handle
	}
	label := fleet.Label(r, fleet.Scope{})
	if jsonOut {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			Host         string `json:"host"`
			WindowID     string `json:"window_id"`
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
			Host: host, WindowID: r.WindowID, Handle: handle, Label: label, Agent: r.Name, Session: g.Session,
			Recorded: r.State, PaneVerdict: verdict.String(),
			Disagrees:   !verdict.AgreesWith(r.State),
			PromptCount: prompts, StagedInput: staged,
			PaneContents: text,
		})
	}
	muted := cliMuted()
	fmt.Fprintf(out, "%s  %s  (%s)\n", cliAccent().Render(firstNonEmpty(handle, host+":"+r.WindowID)), firstNonEmpty(label, r.Name), groupLabel(g))
	fmt.Fprintf(out, "%s recorded=%s  pane=%s\n", muted.Render("state:"), dashIfEmpty(r.State), verdict.String())
	if g.HostState != nil {
		fmt.Fprintln(out, muted.Render(hostNote(host, *g.HostState, true, statusNow())))
	}
	fmt.Fprintln(out, muted.Render(strings.Repeat("─", 72)))
	fmt.Fprintln(out, strings.TrimRight(text, "\n"))
	return nil
}

// staleStateCell marks the state of a row from a host whose rows are last
// known ("working?"), so it reads as stale without colour.
func staleStateCell(g fleet.Group, c cell) cell {
	if !g.Live() && c.text != "" && c.text != "-" {
		c.text += "?"
	}
	return c
}
