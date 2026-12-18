package hosts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/blsmth/agentctl/internal/ratelimit"
	"github.com/blsmth/agentctl/internal/remoteapproval"
)

// Approval is one pending approval as a host's GET /v1/approvals/{id} and
// its SSE "approval" event show it (the JSON of serve's approvalView; hosts
// cannot import serve). Every field is the host's untrusted text: hash it
// as received (PayloadOK), and clean it before showing it.
type Approval struct {
	ID          string                 `json:"id"`
	Kind        string                 `json:"kind"`
	AskingAgent string                 `json:"asking_agent"`
	Session     string                 `json:"session"`
	Project     string                 `json:"project"`
	WindowID    string                 `json:"window_id"`
	TargetAgent string                 `json:"target_agent"`
	Issue       int                    `json:"issue"`
	Prompt      string                 `json:"prompt"`
	Command     string                 `json:"command"`
	Details     remoteapproval.Details `json:"details"`
	Opened      string                 `json:"opened"`
	Deadline    string                 `json:"deadline"`
	// PayloadSHA256 is the host's remoteapproval.PayloadHash of the fields
	// above; an answer must carry it.
	PayloadSHA256 string `json:"payload_sha256"`
	// Status is "pending" on GET /v1/approvals/{id}; empty on the event.
	Status string `json:"status,omitempty"`
}

// ApprovalResolved is a host's SSE "approval_resolved" event.
type ApprovalResolved struct {
	ID       string `json:"id"`
	Session  string `json:"session"`
	WindowID string `json:"window_id"`
	Outcome  string `json:"outcome"`
	Decision string `json:"decision,omitempty"`
}

// request is the remoteapproval.Request the host hashed.
func (a Approval) request() remoteapproval.Request {
	return remoteapproval.Request{
		ID: a.ID, Kind: a.Kind, AskingAgent: a.AskingAgent, Session: a.Session, WindowID: a.WindowID,
		TargetAgent: a.TargetAgent, Issue: a.Issue, Prompt: a.Prompt, Command: a.Command, Details: a.Details,
	}
}

// Hash is this machine's remoteapproval.PayloadHash of the approval as
// received.
func (a Approval) Hash() string { return remoteapproval.PayloadHash(a.request()) }

// PayloadOK reports whether the approval is well formed and the host's
// payload hash matches the one this machine computes from the same fields.
// A mismatch means the two builds disagree on what is hashed (build skew):
// this machine could not prove it shows what the host would run, so it must
// show nothing.
func (a Approval) PayloadOK() bool {
	return remoteapproval.ValidID(a.ID) && a.PayloadSHA256 != "" && a.Hash() == a.PayloadSHA256
}

// DeadlineTime is the approval's deadline; zero when the host sent none or
// an unparsable one.
func (a Approval) DeadlineTime() time.Time {
	t, err := time.Parse(time.RFC3339, a.Deadline)
	if err != nil {
		return time.Time{}
	}
	return t
}

// ErrApprovalNotPending: the approval is no longer pending on the host
// (answered on the phone or the host, timed out, or unknown).
var ErrApprovalNotPending = errors.New("the approval is no longer pending on the host")

// Approval fetches one pending approval: GET /v1/approvals/{id}. A resolved
// or unknown approval is ErrApprovalNotPending.
func (c *Client) Approval(ctx context.Context, id string) (Approval, error) {
	if !remoteapproval.ValidID(id) {
		return Approval{}, fmt.Errorf("invalid approval id %q", id)
	}
	var raw json.RawMessage
	err := c.Do(ctx, http.MethodGet, "/v1/approvals/"+url.PathEscape(id), nil, &raw)
	if e, ok := errors.AsType[*APIError](err); ok && e.Status == http.StatusNotFound {
		return Approval{}, ErrApprovalNotPending
	}
	if err != nil {
		return Approval{}, err
	}
	var a Approval
	if err := json.Unmarshal(raw, &a); err != nil {
		return Approval{}, fmt.Errorf("host %s: decoding approval: %w", c.label(), err)
	}
	if a.Status != "pending" || a.ID != id {
		return Approval{}, ErrApprovalNotPending
	}
	return a, nil
}

// AnswerApproval posts a human's decision for approval id, bound to the
// payload hash of what was shown: POST /v1/approvals/{id} (approve scope).
// A 404 or 409 (answered elsewhere, expired, changed) is
// ErrApprovalNotPending wrapping the host's error.
func (c *Client) AnswerApproval(ctx context.Context, id, decision, payloadSHA256 string) error {
	if decision != remoteapproval.Allow && decision != remoteapproval.Deny {
		return fmt.Errorf("invalid decision %q", decision)
	}
	if !remoteapproval.ValidID(id) {
		return fmt.Errorf("invalid approval id %q", id)
	}
	in := struct {
		Decision      string `json:"decision"`
		PayloadSHA256 string `json:"payload_sha256"`
	}{decision, payloadSHA256}
	err := c.Do(ctx, http.MethodPost, "/v1/approvals/"+url.PathEscape(id), in, nil)
	if e, ok := errors.AsType[*APIError](err); ok && (e.Status == http.StatusNotFound || e.Status == http.StatusConflict) {
		return fmt.Errorf("%w: %v", ErrApprovalNotPending, e)
	}
	return err
}

// PresencePath is the host route a controller reports the person's laptop
// activity to.
const PresencePath = "/v1/controller/presence"

// ReportPresence tells the host whether the person is at this machine:
// POST /v1/controller/presence (read scope). The host holds its phone
// pushes while a controller reported active recently.
func (c *Client) ReportPresence(ctx context.Context, laptopActive bool) error {
	in := struct {
		LaptopActive bool `json:"laptop_active"`
	}{laptopActive}
	return c.Do(ctx, http.MethodPost, PresencePath, in, nil)
}

// Paths of the usage exchange (serve's /v1/ratelimits routes).
const (
	RatelimitsPath     = "/v1/ratelimits"
	RatelimitsPeerPath = "/v1/ratelimits/peer"
)

// RatelimitsBody is the body of GET /v1/ratelimits and POST
// /v1/ratelimits/peer.
type RatelimitsBody struct {
	Accounts []ratelimit.AccountLimits `json:"accounts"`
}

// Ratelimits reads the host's own 5h/7d readings: GET /v1/ratelimits (read
// scope).
func (c *Client) Ratelimits(ctx context.Context) ([]ratelimit.AccountLimits, error) {
	var out RatelimitsBody
	if err := c.Do(ctx, http.MethodGet, RatelimitsPath, nil, &out); err != nil {
		return nil, err
	}
	return out.Accounts, nil
}

// PushRatelimits hands the host this machine's own readings: POST
// /v1/ratelimits/peer (act scope).
func (c *Client) PushRatelimits(ctx context.Context, accounts []ratelimit.AccountLimits) error {
	return c.Do(ctx, http.MethodPost, RatelimitsPeerPath, RatelimitsBody{Accounts: accounts}, nil)
}
