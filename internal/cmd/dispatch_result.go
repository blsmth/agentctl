package cmd

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/blsmth/agentctl/internal/dispatch"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/tmux"
)

// dispatchResultPrefix starts the machine-readable line a successful dispatch
// prints after its human line.
const dispatchResultPrefix = "dispatch-result: "

// findMainPane resolves a window's main pane ID. Seam for tests.
var findMainPane = tmux.FindMainPane

// resultHandle is sessionID's handle among the sessions known on this machine,
// as `agentctl status` shows it. Seam for tests.
var resultHandle = func(sessionID string) string {
	groups, _ := loadFleetGroups()
	return fleet.NewIndex(groups, allClosed()).HandleFor(sessionID)
}

// dispatchResultLine is the JSON a dispatch hands back to its caller.
type dispatchResultLine struct {
	Window         string  `json:"window"`
	Pane           string  `json:"pane"`
	Handle         string  `json:"handle"`
	SessionName    string  `json:"session_name"`
	Nick           string  `json:"nick"`
	Agent          string  `json:"agent"`
	Mode           string  `json:"mode"`
	Branch         string  `json:"branch"`
	Worktree       string  `json:"worktree"`
	SharedCheckout bool    `json:"shared_checkout"`
	Model          string  `json:"model"`
	Account        string  `json:"account"`
	Harness        string  `json:"harness"`
	ReviewPR       *int    `json:"review_pr,omitempty"`
	AuthorWindow   *string `json:"author_window,omitempty"`
	AuthorFound    *bool   `json:"author_found,omitempty"`
	// Host is the paired remote host a `dispatch --host` launched on; Window
	// and Handle are then host-qualified (homelab:@12), SessionName and Pane
	// are empty (SendMessage cannot reach the worker) and Messaging says
	// how its news arrives ("agentctl-notice"). Both omitted for a local
	// dispatch.
	Host      string `json:"host,omitempty"`
	Messaging string `json:"messaging,omitempty"`
}

// newDispatchResultLine builds the line for res. A review adds the PR and its
// author (author_window null when none was found).
func newDispatchResultLine(res dispatch.Result, review bool) dispatchResultLine {
	l := dispatchResultLine{
		Window:         res.WindowID,
		Handle:         resultHandle(res.SessionID),
		SessionName:    res.SessionName,
		Nick:           res.Nick,
		Agent:          res.AgentName,
		Mode:           res.Mode,
		Branch:         res.Branch,
		Worktree:       res.WorkDir,
		SharedCheckout: res.SharedCheckout,
		Model:          res.Model,
		Account:        res.Account,
		Harness:        res.Harness,
	}
	if res.WindowID != "" {
		l.Pane = findMainPane(res.WindowID)
	}
	if review {
		found := res.ReviewAuthorWindow != ""
		l.ReviewPR, l.AuthorFound = &res.ReviewPR, &found
		if found {
			l.AuthorWindow = &res.ReviewAuthorWindow
		}
	}
	return l
}

// printDispatchResult writes the `dispatch-result: {json}` line. Plain text:
// no OSC-8 links, so a caller can parse it as is.
func printDispatchResult(w io.Writer, res dispatch.Result, review bool) {
	l := newDispatchResultLine(res, review)
	b, err := marshalResultLine(l, review)
	if err != nil {
		return
	}
	fmt.Fprintf(w, "%s%s\n", dispatchResultPrefix, b)
}

// marshalResultLine encodes l; for a review it writes author_window as null
// when no author was found rather than omitting it.
func marshalResultLine(l dispatchResultLine, review bool) ([]byte, error) {
	if !review || l.AuthorWindow != nil {
		return json.Marshal(l)
	}
	type withNull struct {
		dispatchResultLine
		AuthorWindow *string `json:"author_window"`
	}
	return json.Marshal(withNull{dispatchResultLine: l})
}
