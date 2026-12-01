package hooks

import (
	"sync"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// sessionIndexFn loads the machine-wide session index that handles are
// unique within, at most once per hook process. It reads window records and
// the ledger only (no tmux). A seam so tests never read the real ones.
var sessionIndexFn = sync.OnceValue(fleet.LoadHandleIndex)

// alertHandle is the window's session handle for a notification subtitle,
// "" before it has a session ID.
func alertHandle(ws windowstate.WindowState) string {
	if ws.SessionID == "" {
		return ""
	}
	return sessionIndexFn().HandleFor(ws.SessionID)
}
