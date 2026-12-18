package hosts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/remoteapproval"
)

// Remote dispatch modes (the host's POST /v1/remote/dispatch "mode").
const (
	DispatchModeIssue = "issue"
	DispatchModeAdhoc = "adhoc"
)

// DispatchRequest is the body of the host's POST /v1/remote/dispatch and
// /v1/remote/dispatch/plan: an issue or ad-hoc dispatch this machine's
// approval already covered. The plan route ignores Approval.
type DispatchRequest struct {
	Repo   string `json:"repo"`
	Mode   string `json:"mode"`
	Issue  int    `json:"issue,omitempty"`
	Prompt string `json:"prompt,omitempty"`
	// Spec is the issue's ticket spec, sent verbatim: the host never reads
	// its own context store for a remote dispatch.
	Spec       *DispatchSpec    `json:"spec,omitempty"`
	Agent      string           `json:"agent,omitempty"`
	Model      string           `json:"model,omitempty"`
	Backend    string           `json:"backend,omitempty"`
	Effort     string           `json:"effort,omitempty"`
	Account    string           `json:"account,omitempty"`
	Harness    string           `json:"harness,omitempty"`
	NoWorktree bool             `json:"no_worktree,omitempty"`
	Template   string           `json:"template,omitempty"`
	Parent     DispatchParent   `json:"parent"`
	Approval   DispatchApproval `json:"approval"`
}

// DispatchSpec is a ticket spec as the host takes it.
type DispatchSpec struct {
	Key     string `json:"key"`
	Agent   string `json:"agent,omitempty"`
	Content string `json:"content"`
}

// DispatchParent is the window on this machine that asked for the dispatch.
type DispatchParent struct {
	ControllerWindow string `json:"controller_window,omitempty"`
	SessionID        string `json:"session_id,omitempty"`
	Agent            string `json:"agent,omitempty"`
}

// Approval sources a dispatch claims.
const (
	ApprovalLaptop = "laptop"
	ApprovalPhone  = "phone"
	ApprovalShell  = "shell"
)

// DispatchApproval is the approval a dispatch claims: where it was given,
// its reference and the SHA-256 of the approved payload. The host records
// it; it does not verify it.
type DispatchApproval struct {
	Source        string `json:"source"`
	ID            string `json:"id,omitempty"`
	PayloadSHA256 string `json:"payload_sha256,omitempty"`
}

// DispatchPlan is the host's answer to a plan request: what the dispatch
// would run there.
type DispatchPlan struct {
	remoteapproval.Details
	ResolvedDir string `json:"resolved_dir"`
	RepoCloned  bool   `json:"repo_cloned"`
}

// DispatchResult is the host's answer to a dispatch: its dispatch-result
// JSON, the tmux session it launched in, and the window and session IDs.
type DispatchResult struct {
	Result      json.RawMessage `json:"result"`
	HostSession string          `json:"host_session"`
	WindowID    string          `json:"window_id"`
	SessionID   string          `json:"session_id"`
}

// dispatchTimeout bounds a dispatch call: the host's own launch timeout
// (120s) plus room for its answer.
const dispatchTimeout = 140 * time.Second

// ErrNoDispatchScope is a host this machine was paired with without the
// dispatch scope.
var ErrNoDispatchScope = errors.New("this machine was paired without the dispatch scope: pair it again with `agentctl serve pair --controller --scopes read,act,approve,dispatch` on the host and `agentctl host add`")

// DispatchPlan asks the host what req would run there. It launches nothing.
func (c *Client) DispatchPlan(ctx context.Context, req DispatchRequest) (DispatchPlan, error) {
	var p DispatchPlan
	if !c.host.Allows(ScopeDispatch) {
		return p, ErrNoDispatchScope
	}
	if err := c.Do(ctx, http.MethodPost, "/v1/remote/dispatch/plan", req, &p); err != nil {
		return DispatchPlan{}, err
	}
	CleanStrings(&p)
	return p, nil
}

// Dispatch launches req on the host. It waits for the launch (up to the
// host's own timeout), so it does not use the client's request timeout.
func (c *Client) Dispatch(ctx context.Context, req DispatchRequest) (DispatchResult, error) {
	var r DispatchResult
	if !c.host.Allows(ScopeDispatch) {
		return r, ErrNoDispatchScope
	}
	ctx, cancel := context.WithTimeout(ctx, dispatchTimeout)
	defer cancel()
	if err := c.doWith(ctx, c.stream, http.MethodPost, "/v1/remote/dispatch", req, &r); err != nil {
		return DispatchResult{}, err
	}
	if !ValidWindowID(r.WindowID) {
		return DispatchResult{}, fmt.Errorf("host %s: the dispatch answer has no valid window ID (%q)", c.label(), Clean(r.WindowID))
	}
	r.HostSession, r.SessionID = Clean(r.HostSession), Clean(r.SessionID)
	return r, nil
}

// Window fetches one window of the host: GET /v1/sessions/{s}/windows/{w}
// (read scope). A window the host no longer has is an *APIError with
// status 404 (IsNotFound).
func (c *Client) Window(ctx context.Context, session, windowID string) (fleet.Window, error) {
	var w fleet.Window
	if err := c.host.Can(ActionView); err != nil {
		return w, err
	}
	if err := c.Do(ctx, http.MethodGet, WindowPath(session, windowID, ""), nil, &w); err != nil {
		return fleet.Window{}, err
	}
	CleanStrings(&w)
	return w, nil
}

// IsNotFound reports whether err is the host answering 404.
func IsNotFound(err error) bool {
	if e, ok := errors.AsType[*APIError](err); ok {
		return e.Status == http.StatusNotFound
	}
	return false
}
