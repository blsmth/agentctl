package cmd

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/nick"
	"github.com/blsmth/agentctl/internal/tmux"
)

// statusTarget is what a window reference resolved to: a live window's row,
// or a closed session (closed != nil, row zero).
type statusTarget struct {
	row    statusRow
	closed *fleet.Session
	// pane is the tmux pane the reference named (%P, @N.%P), "" when it named
	// the window only.
	pane string
}

// errNoWindow marks a reference nothing matched, as opposed to one that is
// ambiguous or inconsistent.
var errNoWindow = errors.New("no agent window matches")

// paneWindowFn asks tmux which window owns a pane ("" when it is unknown). A
// seam for tests.
var paneWindowFn = tmux.WindowIDForPane

// listAgentsRefSuffix is the " [11317e]" Claude Code appends to a duplicated
// session name in ListAgents.
var listAgentsRefSuffix = regexp.MustCompile(`\s*\[[0-9a-fA-F]+\]$`)

var (
	windowPaneRef = regexp.MustCompile(`^(@\d+)\.(%\d+)$`)
	paneRef       = regexp.MustCompile(`^%\d+$`)
)

// acceptedRefForms is the one-line list the not-found error ends with.
const acceptedRefForms = "accepted: @N, N, %P, @N.%P, <session>:<ref>, a handle or session ID, a Claude Code session name, a nick (proud-raven), or a window name"

// handleLike reports whether ref could be a session handle or ID: at least
// fleet.MinHandle hex digits (and the dashes of a full UUID).
func handleLike(ref string) bool {
	if len(ref) < fleet.MinHandle {
		return false
	}
	for _, c := range strings.ToLower(ref) {
		if !strings.ContainsRune("0123456789abcdef-", c) {
			return false
		}
	}
	return true
}

// resolveTarget resolves the reference every window-taking command accepts:
//
//   - "@N" is that tmux window, as always; a bare number is the same;
//   - "%P" is the window owning pane %P, and "@N.%P" window @N, which must
//     own %P (never silently the window alone);
//   - a handle or full session ID (hex, 4+ characters) is the session with
//     that ID prefix, live or closed. Ambiguity is an error listing the
//     candidates with their labels;
//   - an agent's window name, or its Claude Code session name (the name
//     ListAgents shows, with or without its " [ref]" suffix);
//   - a live window's nick ("proud-raven"), tried after every other form
//     so it can never shadow one;
//   - "<tmux session>:<ref>", the ListAgents location: the prefix is dropped,
//     because window and pane IDs are unique per tmux server and the prefix is
//     often a hub view session that merely links the window. A prefix naming a
//     configured remote host is not dropped but refused (remote windows are
//     not supported here).
//
// A handle is tried before a bare number because a 4-digit handle ("1234") is
// indistinguishable from a window number; write "@1234" for the window.
func resolveTarget(rows []statusRow, ix *fleet.Index, ref string) (statusTarget, error) {
	ref = strings.TrimSpace(listAgentsRefSuffix.ReplaceAllString(strings.TrimSpace(ref), ""))
	if host, _, ok := parseHostRef(ref); ok {
		return statusTarget{}, fmt.Errorf("%q is a remote window (host %q); this command works on local windows only", ref, host)
	}
	tgt, err := resolveRef(rows, ix, ref)
	if err == nil || !errors.Is(err, errNoWindow) {
		return tgt, err
	}
	// "<tmux session>:<ref>": a window whose own name contains a colon
	// ("go-engineer:5") was tried whole above.
	if _, rest, ok := strings.Cut(ref, ":"); ok && strings.TrimSpace(rest) != "" {
		if t2, err2 := resolveRef(rows, ix, strings.TrimSpace(rest)); err2 == nil || !errors.Is(err2, errNoWindow) {
			return t2, err2
		}
	}
	return statusTarget{}, err
}

// resolveRef resolves one reference with no session prefix.
func resolveRef(rows []statusRow, ix *fleet.Index, ref string) (statusTarget, error) {
	if m := windowPaneRef.FindStringSubmatch(ref); m != nil {
		return resolveWindowPane(rows, m[1], m[2])
	}
	if paneRef.MatchString(ref) {
		return resolvePane(rows, ref)
	}
	if ref != "" && !strings.HasPrefix(ref, "@") && handleLike(ref) {
		s, err := ix.Resolve(ref)
		var amb *fleet.AmbiguousError
		switch {
		case err == nil:
			return targetFromSession(rows, s)
		case errors.As(err, &amb):
			return statusTarget{}, err
		}
	}
	sr, err := findWindow(rows, ref)
	if errors.Is(err, errNoWindow) && ref != "" {
		if sr, ok, serr := findBySessionName(rows, ref); serr != nil {
			return statusTarget{}, serr
		} else if ok {
			return statusTarget{row: sr}, nil
		}
		if sr, ok, nerr := findByNick(rows, ref); nerr != nil {
			return statusTarget{}, nerr
		} else if ok {
			return statusTarget{row: sr}, nil
		}
	}
	if err != nil {
		if handleLike(ref) {
			return statusTarget{}, fmt.Errorf("unknown session or window %q (try `agentctl status`): %w", ref, err)
		}
		return statusTarget{}, err
	}
	return statusTarget{row: sr}, nil
}

// localRowByWindow is the local row for a tmux window ID.
func localRowByWindow(rows []statusRow, windowID string) (statusRow, bool) {
	for _, sr := range rows {
		if sr.group.Host == "" && !sr.closed && sr.row.WindowID == windowID {
			return sr, true
		}
	}
	return statusRow{}, false
}

// resolvePane finds the agent window owning pane: windowstate's main_pane
// first, then tmux.
func resolvePane(rows []statusRow, pane string) (statusTarget, error) {
	for _, sr := range rows {
		if sr.group.Host == "" && !sr.closed && sr.meta.MainPane == pane {
			return statusTarget{row: sr, pane: pane}, nil
		}
	}
	wid := paneWindowFn(pane)
	if wid == "" {
		return statusTarget{}, fmt.Errorf("pane %s: %w (no such pane; %s)", pane, errNoWindow, acceptedRefForms)
	}
	sr, ok := localRowByWindow(rows, wid)
	if !ok {
		return statusTarget{}, fmt.Errorf("pane %s is in window %s, which is not an agent window", pane, wid)
	}
	return statusTarget{row: sr, pane: pane}, nil
}

// resolveWindowPane resolves "@N.%P": window @N, which must own pane %P.
func resolveWindowPane(rows []statusRow, window, pane string) (statusTarget, error) {
	sr, ok := localRowByWindow(rows, window)
	if !ok {
		return statusTarget{}, fmt.Errorf("window %s: %w (%s)", window, errNoWindow, acceptedRefForms)
	}
	if sr.meta.MainPane != pane {
		if wid := paneWindowFn(pane); wid != window {
			if wid == "" {
				return statusTarget{}, fmt.Errorf("pane %s does not exist, so it is not in window %s", pane, window)
			}
			return statusTarget{}, fmt.Errorf("pane %s is in window %s, not %s", pane, wid, window)
		}
	}
	return statusTarget{row: sr, pane: pane}, nil
}

// findBySessionName matches ref exactly against the Claude Code session names
// of the local rows. More than one match is an error listing the candidates.
func findBySessionName(rows []statusRow, ref string) (statusRow, bool, error) {
	var hit []statusRow
	for _, sr := range rows {
		if sr.group.Host != "" || sr.closed {
			continue
		}
		if ref == sr.meta.SessionName || ref == sr.meta.RequestedSessionName || ref == sr.row.SessionName {
			hit = append(hit, sr)
		}
	}
	switch len(hit) {
	case 0:
		return statusRow{}, false, nil
	case 1:
		return hit[0], true, nil
	}
	var ids []string
	for _, sr := range hit {
		ids = append(ids, sr.row.WindowID+" in "+sr.group.Project)
	}
	return statusRow{}, false, fmt.Errorf("%q is ambiguous — matches %s; use a window ID", ref, strings.Join(ids, ", "))
}

// findByNick matches ref exactly against the nicks of the live local rows.
// Closed rows never match, so a nick a closed window once had resolves to
// the live window holding it now. Nicks are unique among live windows by
// construction, so more than one match (a launch race) is an error listing
// the candidates.
func findByNick(rows []statusRow, ref string) (statusRow, bool, error) {
	if !nick.Valid(ref) {
		return statusRow{}, false, nil
	}
	var hit []statusRow
	for _, sr := range rows {
		if sr.group.Host != "" || sr.closed {
			continue
		}
		if sr.nick() == ref {
			hit = append(hit, sr)
		}
	}
	switch len(hit) {
	case 0:
		return statusRow{}, false, nil
	case 1:
		return hit[0], true, nil
	}
	var ids []string
	for _, sr := range hit {
		ids = append(ids, sr.row.WindowID+" in "+sr.group.Project)
	}
	return statusRow{}, false, fmt.Errorf("nick %q is ambiguous — matches %s; use a window ID", ref, strings.Join(ids, ", "))
}

func targetFromSession(rows []statusRow, s fleet.Session) (statusTarget, error) {
	if !s.Live {
		return statusTarget{closed: &s}, nil
	}
	for _, sr := range rows {
		if sr.row.SessionID == s.SessionID {
			return statusTarget{row: sr}, nil
		}
	}
	// Live but filtered out of rows (cannot happen for unfiltered callers).
	return statusTarget{}, fmt.Errorf("session %s is not among the listed windows", s.Handle)
}

// loadTarget loads every live session and resolves ref against them and the
// closed ledger.
func loadTarget(ref string) (statusTarget, error) {
	rows, groups, err := collectStatusRows(StatusOptions{Local: true})
	if err != nil {
		return statusTarget{}, err
	}
	return resolveTarget(rows, loadSessionIndex(groups), ref)
}
