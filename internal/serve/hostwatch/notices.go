package hostwatch

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/notify"
	"github.com/blsmth/agentctl/internal/textutil"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// ErrNoticeUndeliverable is what Local.Deliver returns when a notice can
// never be delivered: the parent window is gone or now runs a different
// session. The notice is dropped; any other error is retried.
var ErrNoticeUndeliverable = errors.New("the parent window is gone or runs another session")

// Notice lifetimes.
const (
	// noticeMaxAge: a remote window first seen already done or failed is
	// announced only when it got there within this long (a newly paired
	// host does not replay its history).
	noticeMaxAge = 24 * time.Hour
	// noticeGiveUp: a notice not delivered within this long (the parent
	// stayed busy behind a dialog) is dropped.
	noticeGiveUp = time.Hour
	// maxNoticeDetailRunes bounds the recap or error in a notice line.
	maxNoticeDetailRunes = 200
)

// Notice kinds.
const (
	noticeIdle   = "idle"
	noticeDone   = "done"
	noticeFailed = "failed"
)

// pendingNotice is a notice waiting to be typed into its parent window.
type pendingNotice struct {
	key           hosts.NoticeKey
	parentWindow  string
	parentSession string
	text          string
	since         time.Time
}

// noticeKind is what a notice would say about w: failed to launch, done,
// idle, or "" for a window with nothing to report (working, blocked, still
// launching).
func noticeKind(w fleet.Window) string {
	switch {
	case w.Launch == windowstate.LaunchFailed:
		return noticeFailed
	case w.Done:
		return noticeDone
	case w.State == "idle" && w.Launch != windowstate.LaunchPending && w.Launch != windowstate.LaunchTrustPrompt:
		return noticeIdle
	}
	return ""
}

// noticeDue returns the notice kind cur is due, given the last known
// version of the window (had is false for a window not seen before): a
// change into idle, done or failed, or a new spell of one (its state_since
// moved: it worked and went idle again while this machine was not
// listening). A window seen for the first time is announced only when it is
// done or failed, recently; a first-seen idle window is a worker that has
// not started yet, or history.
func noticeDue(prev fleet.Window, had bool, cur fleet.Window, now time.Time) string {
	k := noticeKind(cur)
	if k == "" {
		return ""
	}
	if had {
		if noticeKind(prev) == k && prev.StateSince == cur.StateSince {
			return ""
		}
		return k
	}
	if k == noticeIdle {
		return ""
	}
	t, err := time.Parse(time.RFC3339, cur.StateSince)
	if err != nil || now.Sub(t) > noticeMaxAge {
		return ""
	}
	return k
}

// isChildOf reports whether w was dispatched to its host by this machine
// (`dispatch --host`): its remote_parent names this machine's controller ID
// on the host, a window and that window's session.
func isChildOf(w fleet.Window, controllerID string) bool {
	rp := w.RemoteParent
	return controllerID != "" && rp.ControllerID == controllerID && hosts.ValidWindowID(rp.Window) && rp.SessionID != ""
}

// noticeKeyOf is the ledger key of a notice about w.
func noticeKeyOf(w fleet.Window) hosts.NoticeKey {
	return hosts.NoticeKey{Window: w.WindowID, SessionID: cmp.Or(w.SessionID, w.Handle), StateSince: w.StateSince}
}

// noticeText is the one line typed into the parent window, e.g.
//
//	[agentctl] homelab:@12 go-engineer (issue #42) is done: <recap>; PR <url>. agentctl status peek homelab:@12
//
// Every part from the host is cleaned to one printable line.
func noticeText(host string, w fleet.Window, kind string) string {
	ref := host + ":" + hosts.Clean(w.WindowID)
	who := hosts.Clean(cmp.Or(w.Agent, w.Label))
	if who == "" {
		who = "agent"
	}
	if w.Issue > 0 {
		who += fmt.Sprintf(" (issue #%d)", w.Issue)
	} else if w.ReviewPR > 0 {
		who += fmt.Sprintf(" (review of PR #%d)", w.ReviewPR)
	}
	var verb, detail string
	switch kind {
	case noticeFailed:
		verb, detail = "failed to launch", w.LaunchError
	case noticeDone:
		verb, detail = "is done", w.Recap
	default:
		verb, detail = "is idle", w.Recap
	}
	var b strings.Builder
	b.WriteString("[agentctl] " + ref + " " + who + " " + verb)
	if d := strings.TrimSpace(hosts.Clean(detail)); d != "" {
		b.WriteString(": " + textutil.Truncate(d, maxNoticeDetailRunes, "…"))
	}
	if u := prURL(w.PRURL); u != "" {
		b.WriteString("; PR " + u)
	}
	b.WriteString(". agentctl status peek " + ref)
	return b.String()
}

// prURL is u when it is a plain https URL, else "".
func prURL(u string) string {
	u = hosts.Clean(strings.TrimSpace(u))
	p, err := url.Parse(u)
	if err != nil || p.Scheme != "https" || p.Host == "" || strings.ContainsAny(u, " ") {
		return ""
	}
	return u
}

// observe compares a host's windows before and after one stream event and
// acts on the changes: a desktop alert for a row that went blocked, and a
// queued completion notice for a child that went idle, done or failed.
func (w *Watcher) observe(h hosts.Host, st *hostState, prev []hosts.Group, now time.Time) {
	cfg := w.opts.Config()
	known := make(map[string]fleet.Window)
	for _, g := range prev {
		for _, win := range g.Windows {
			known[win.WindowID] = win
		}
	}
	for _, g := range st.cache.Groups {
		for _, cur := range g.Windows {
			p, had := known[cur.WindowID]
			if cur.State == "blocked" && (!had || p.State != "blocked") && cfg.NotifyEnabled() {
				w.alertBlocked(h.Name, g, cur)
			}
			if !cfg.CompletionNoticesEnabled() || !isChildOf(cur, h.ControllerID) {
				continue
			}
			kind := noticeDue(p, had, cur, now)
			if kind == "" {
				continue
			}
			k := noticeKeyOf(cur)
			if st.notices.Delivered(k) {
				continue
			}
			st.pending[k] = pendingNotice{
				key: k, parentWindow: cur.RemoteParent.Window, parentSession: cur.RemoteParent.SessionID,
				text: noticeText(h.Name, cur, kind), since: now,
			}
		}
	}
}

// alertBlocked raises the desktop notification for a remote row that went
// blocked, with the host as the subtitle.
func (w *Watcher) alertBlocked(host string, g hosts.Group, win fleet.Window) {
	name := hosts.Clean(cmp.Or(win.Label, win.Agent))
	if name == "" {
		name = "agent"
	}
	msg := "Waiting for approval"
	if tool := hosts.Clean(win.PendingTool); tool != "" {
		msg = tool
		if d := hosts.Clean(win.PendingToolDetail); d != "" {
			msg += ": " + d
		}
	}
	w.opts.Alert(notify.Options{
		Title:    name + " needs input",
		Subtitle: host,
		Message:  textutil.Truncate(msg, maxNoticeDetailRunes, "…"),
		Env: map[string]string{
			"AGENTCTL_AGENT_NAME":        hosts.Clean(win.Agent),
			"AGENTCTL_NOTIFICATION_TYPE": "remote_blocked",
			"AGENTCTL_HOST":              host,
			"AGENTCTL_REMOTE_WINDOW":     host + ":" + hosts.Clean(win.WindowID),
			"AGENTCTL_SESSION_NAME":      hosts.Clean(g.Session),
		},
	})
}

// deliverNotices types each pending notice whose window still reports what
// the notice says into its parent window, and records it in the ledger.
func (w *Watcher) deliverNotices(h hosts.Host, st *hostState, now time.Time) {
	if len(st.pending) == 0 {
		return
	}
	deliver := w.local().Deliver
	current := make(map[string]fleet.Window)
	for _, g := range st.cache.Groups {
		for _, win := range g.Windows {
			current[win.WindowID] = win
		}
	}
	for k, n := range st.pending {
		cur, ok := current[k.Window]
		switch {
		case st.notices.Delivered(k):
			delete(st.pending, k)
			continue
		case !ok || noticeKeyOf(cur) != k || noticeKind(cur) == "":
			// The window moved on (working again, closed): the notice is stale.
			delete(st.pending, k)
			continue
		case now.Sub(n.since) > noticeGiveUp:
			logging.Log("hostwatch: %s: dropping the notice for %s after %s undelivered", h.Name, k.Window, noticeGiveUp)
			delete(st.pending, k)
			continue
		case deliver == nil:
			continue
		}
		err := deliver(n.parentWindow, n.parentSession, n.text)
		switch {
		case err == nil:
			logging.Log("hostwatch: %s: notice for %s typed into %s", h.Name, k.Window, n.parentWindow)
			delete(st.pending, k)
			if rerr := st.notices.Record(k, now); rerr != nil {
				logging.Warn("hostwatch: %v", rerr)
			}
		case errors.Is(err, ErrNoticeUndeliverable):
			logging.Log("hostwatch: %s: notice for %s dropped: %v", h.Name, k.Window, err)
			delete(st.pending, k)
		default:
			logging.Debug("hostwatch: %s: notice for %s not delivered yet: %v", h.Name, k.Window, err)
		}
	}
}
