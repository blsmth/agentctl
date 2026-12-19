package serve

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"time"

	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/serve/fleetwatch"
	"github.com/blsmth/agentctl/internal/serve/hostwatch"
)

// Completion notices from paired hosts: hostwatch calls deliverRemoteNotice
// to type a one-line `[agentctl] homelab:@12 ... is done ...` notice into
// the window on this machine that ran `dispatch --host`.

// codeSessionChanged: the parent window now runs another session.
const codeSessionChanged = "session_changed"

// deliverRemoteNotice types text into this machine's window, through the
// same guarded path as a queued phone message (accepted while the agent
// works or idles, refused on a dialog), and only while the window still
// runs session sessionID (checked under the window lock). A window that is
// gone or runs another session is hostwatch.ErrNoticeUndeliverable; any
// other refusal is retried by hostwatch. A notice the inject path typed but
// could not confirm submitted returns nil (audited "ok_unconfirmed"): the
// text is in the window, and a retry would type it twice. Each delivery is
// audited as "remote_notice".
func (s *Server) deliverRemoteNotice(window, sessionID, text string) error {
	if !hosts.ValidWindowID(window) || sessionID == "" {
		return hostwatch.ErrNoticeUndeliverable
	}
	groups, err := s.fleet.Fleet()
	if err != nil {
		return fmt.Errorf("loading fleet: %w", err)
	}
	session := ""
	for _, g := range groups {
		for _, w := range g.Windows {
			if w.WindowID == window {
				session = g.Session
			}
		}
	}
	if session == "" {
		return hostwatch.ErrNoticeUndeliverable
	}
	a := auditEntry{
		Time:       s.now().UTC().Format(time.RFC3339Nano),
		DeviceName: "hostwatch",
		Action:     "remote_notice",
		Session:    clip(session),
		Window:     clip(window),
		BodySHA256: bodySHA256(text),
	}
	check := func(rw resolved) (outcome, bool) {
		if rowSessionID(rw.group, rw.index) != sessionID {
			return failure(http.StatusConflict, codeSessionChanged, "the window runs another session"), false
		}
		return outcome{}, true
	}
	out := s.deliverTextChecked(session, window, replyIn{Text: text}, &a, true, false, check)
	// A notice typed but not confirmed submitted (auditUnconfirmed) is a
	// success: hostwatch records it in the ledger and never types it again.
	a.Result = out.auditResult()
	s.recordAudit(a)
	switch {
	case out.status < 400:
		return nil
	case out.code == codeSessionChanged || out.code == codeNotFound:
		return fmt.Errorf("%w: %s", hostwatch.ErrNoticeUndeliverable, out.msg)
	}
	return fmt.Errorf("%s (%s)", out.msg, out.code)
}

// rowSessionID is the agent session of window i of g ("" when unknown).
func rowSessionID(g fleetwatch.Group, i int) string {
	if i < 0 || i >= len(g.Rows) || i >= len(g.Windows) || g.Rows[i].WindowID != g.Windows[i].WindowID {
		return ""
	}
	return g.Rows[i].SessionID
}

// bodySHA256 is the audit hash of a notice's text.
func bodySHA256(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
