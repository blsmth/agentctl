package hosts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// Action is something the laptop can ask a host to do with a window. Which
// ones a controller may do is the host's rule (the credential's scopes, and
// routes the host reserves for paired phones); Host.Can mirrors it so a
// refused action can be shown disabled, with its reason, before a call is
// made. The host stays the authority: it checks again.
type Action string

// Actions on a remote window.
const (
	// ActionView is the live terminal's output and the pane snapshot.
	ActionView Action = "view"
	// ActionInput types into a window: the terminal's keys, a reply or a
	// queued message.
	ActionInput     Action = "input"
	ActionInterrupt Action = "interrupt"
	ActionClose     Action = "close"
	// ActionSweep, ActionDispatch, ActionShell and ActionResume are routes
	// the host reserves for paired phones (serve's PhoneWrite): no
	// controller scope grants them.
	ActionSweep    Action = "sweep"
	ActionDispatch Action = "dispatch"
	ActionShell    Action = "shell"
	ActionResume   Action = "resume"
)

// DisabledError says why an action is not available on a host.
type DisabledError struct {
	Host   string
	Action Action
	Reason string
}

func (e *DisabledError) Error() string {
	return fmt.Sprintf("%s on %s: %s", e.Action, e.Host, e.Reason)
}

// Can reports nil when this controller may do a on the host, else a
// *DisabledError carrying the reason to show.
func (h Host) Can(a Action) error {
	deny := func(reason string) error { return &DisabledError{Host: h.Name, Action: a, Reason: reason} }
	switch a {
	case ActionView:
		if !h.Allows(ScopeRead) {
			return deny("this machine's credential lacks the read scope")
		}
	case ActionInput, ActionInterrupt, ActionClose:
		if !h.Allows(ScopeAct) {
			return deny("this laptop is paired read-only: pair again with the act scope (agentctl host add)")
		}
	case ActionSweep, ActionDispatch, ActionShell, ActionResume:
		return deny("not allowed from this laptop: only " + h.Name + "'s paired phone can do this")
	default:
		return deny("unknown action")
	}
	return nil
}

// ErrNotClosable is the host refusing to close a window that is working or
// blocked (code not_closable): interrupt it first.
var ErrNotClosable = errors.New("the window cannot be closed yet")

// IsNotClosable reports whether err is the host's not_closable refusal.
func IsNotClosable(err error) bool {
	if e, ok := errors.AsType[*APIError](err); ok {
		return e.Status == http.StatusConflict && e.Code == "not_closable"
	}
	return false
}

// WindowPath is the host API path of a window, plus suffix.
func WindowPath(session, windowID, suffix string) string {
	return "/v1/sessions/" + url.PathEscape(session) + "/windows/" + url.PathEscape(strings.TrimPrefix(windowID, "@")) + suffix
}

// post sends a window action after checking the scope here first, so a
// read-only controller never makes the call.
func (c *Client) post(ctx context.Context, a Action, session, windowID, suffix string, in any) error {
	if err := c.host.Can(a); err != nil {
		return err
	}
	if in == nil {
		in = struct{}{}
	}
	return c.Do(ctx, http.MethodPost, WindowPath(session, windowID, suffix), in, nil)
}

// Queue types text into the window and submits it, as a person typing
// mid-turn would; an idle window takes it as a reply.
func (c *Client) Queue(ctx context.Context, session, windowID, text string) error {
	return c.post(ctx, ActionInput, session, windowID, "/queue", struct {
		Text string `json:"text"`
	}{text})
}

// Reply types text into an idle window and submits it.
func (c *Client) Reply(ctx context.Context, session, windowID, text string) error {
	return c.post(ctx, ActionInput, session, windowID, "/reply", struct {
		Text string `json:"text"`
	}{text})
}

// Interrupt sends Escape to the window.
func (c *Client) Interrupt(ctx context.Context, session, windowID string) error {
	return c.post(ctx, ActionInterrupt, session, windowID, "/interrupt", nil)
}

// Close closes a finished or idle window. A working one is refused (see
// IsNotClosable): interrupt it first.
func (c *Client) Close(ctx context.Context, session, windowID string) error {
	return c.post(ctx, ActionClose, session, windowID, "/close", nil)
}

// Pane is the host's GET …/pane answer.
type Pane struct {
	Text    string `json:"text"`
	Verdict string `json:"verdict"`
}

// Pane fetches the window's pane text, cleaned for this machine's terminal.
func (c *Client) Pane(ctx context.Context, session, windowID string, lines int) (Pane, error) {
	var p Pane
	if err := c.host.Can(ActionView); err != nil {
		return p, err
	}
	err := c.Do(ctx, http.MethodGet, WindowPath(session, windowID, "/pane?lines="+strconv.Itoa(lines)), nil, &p)
	p.Text, p.Verdict = CleanText(p.Text), Clean(p.Verdict)
	return p, err
}

// RemoteArtifact is one entry of the host's GET /v1/artifacts.
type RemoteArtifact struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Kind        string    `json:"kind"`
	Project     string    `json:"project,omitempty"`
	Agent       string    `json:"agent,omitempty"`
	Pinned      bool      `json:"pinned,omitempty"`
	Updated     time.Time `json:"updated"`
	RevCount    int       `json:"rev_count"`
	// RawURL is the capability URL of the latest revision, a path on the
	// host; see Client.ResolveURL.
	RawURL string `json:"raw_url"`
}

// Artifacts lists the host's artifacts (read scope), newest first.
func (c *Client) Artifacts(ctx context.Context) ([]RemoteArtifact, error) {
	if err := c.host.Can(ActionView); err != nil {
		return nil, err
	}
	var out struct {
		Artifacts []RemoteArtifact `json:"artifacts"`
	}
	if err := c.Do(ctx, http.MethodGet, "/v1/artifacts", nil, &out); err != nil {
		return nil, err
	}
	CleanStrings(&out)
	return out.Artifacts, nil
}

// ResolveURL makes a path the host returned (a raw_url) absolute on the
// host's address, on its public hostname when public (a /v1/host
// agentctl.public_url) is set. A path that is not rooted at the host is
// refused: the link stays on the host (or the public address the host itself reports).
func (c *Client) ResolveURL(p, public string) (string, error) {
	ref, err := url.Parse(p)
	if err != nil || ref.IsAbs() || ref.Host != "" || !strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("host %s sent a link that is not a path on the host: %q", c.label(), Clean(p))
	}
	base := c.base
	if public != "" {
		if u, err := url.Parse(public); err == nil && u.Scheme == "https" && u.Host != "" {
			base = u
		}
	}
	return base.ResolveReference(ref).String(), nil
}

// DialTerminal opens the window's terminal WebSocket (read scope; the host
// drops input unless the credential has act). The caller closes it.
func (c *Client) DialTerminal(ctx context.Context, session, windowID string) (*websocket.Conn, error) {
	return c.DialTerminalAs(ctx, session, windowID, "")
}

// DialTerminalAs is DialTerminal on behalf of a person or device (the
// X-Agentctl-On-Behalf-Of header the host audits), when onBehalfOf is set.
func (c *Client) DialTerminalAs(ctx context.Context, session, windowID, onBehalfOf string) (*websocket.Conn, error) {
	if err := c.host.Can(ActionView); err != nil {
		return nil, err
	}
	u := c.base.ResolveReference(&url.URL{Path: WindowPath(session, windowID, "/terminal")})
	req, err := c.newRequest(ctx, http.MethodGet, u.RequestURI(), nil)
	if err != nil {
		return nil, err
	}
	header := http.Header{
		"Authorization": req.Header.Values("Authorization"),
		csrfHeader:      {"1"},
	}
	if onBehalfOf != "" {
		header.Set(OnBehalfOfHeader, onBehalfOf)
	}
	conn, resp, err := websocket.Dial(ctx, req.URL.String(), &websocket.DialOptions{
		HTTPClient: c.stream,
		HTTPHeader: header,
	})
	if err != nil {
		if resp != nil {
			defer func() { _ = resp.Body.Close() }()
			return nil, readAPIError(resp)
		}
		return nil, fmt.Errorf("host %s: opening the terminal: %w", c.label(), err)
	}
	return conn, nil
}
