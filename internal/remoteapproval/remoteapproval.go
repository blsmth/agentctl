// Package remoteapproval is the wire protocol between an approval hook and
// agentctl serve for answering approval popups from the phone ("away mode"),
// plus the hook-side client and the guard that checks the control socket
// belongs to the real server before anything is sent to it.
//
// One control-socket connection carries one approval. The hook writes a
// Request, then reads a single Decision line from that same connection; the
// decision is never read from anywhere else. The hook may write a Cancel (or
// just close the connection) when the laptop popup answered first. No message
// the hook can receive on any other channel approves anything.
//
// The package is deliberately small and free of the serve package's
// dependencies so the hook binary path stays light.
package remoteapproval

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/blsmth/agentctl/internal/buildid"
)

// Control-socket ops.
const (
	OpRequest = "approval_request"
	OpCancel  = "approval_cancel"
	OpPing    = "ping"
)

// Kinds of approval.
const (
	KindDispatch = "dispatch"
	KindBash     = "bash"
	// KindCron approves creating, editing, resuming or force-running a scheduled job;
	// TargetAgent is the job's agent and Prompt the job summary plus prompt.
	KindCron = "cron"
	// KindTemplate approves `agentctl template add|edit|rm`; Prompt holds the
	// template file, Details.Template its name and Details.Mode the action.
	KindTemplate = "template"
)

// Decisions.
const (
	Allow = "allow"
	Deny  = "deny"
)

// Cancel reasons sent by the hook.
const (
	ReasonLaptop   = "answered_on_laptop"
	ReasonTimeout  = "timeout"
	ReasonCanceled = "cancelled"
)

// MaxMessageBytes bounds one control-socket line (request or decision).
const MaxMessageBytes = 1 << 20

var idRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ValidID reports whether id is a 128-bit lowercase hex approval ID.
func ValidID(id string) bool { return idRE.MatchString(id) }

// NewID returns a fresh 128-bit random approval ID (hex).
func NewID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generating approval id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// Request opens a remote approval. Prompt is the fully resolved prompt
// (including --prompt-key content); Command is the raw Bash command.
type Request struct {
	Op          string `json:"op"`
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	AskingAgent string `json:"asking_agent"`
	Session     string `json:"session"`
	WindowID    string `json:"window_id"`
	TargetAgent string `json:"target_agent"`
	Issue       int    `json:"issue"`
	Prompt      string `json:"prompt"`
	Command     string `json:"command"`
	// Details is the resolved where/how of a dispatch; zero for other
	// kinds. Part of the payload hash.
	Details  Details   `json:"details"`
	Deadline time.Time `json:"deadline"`
}

// Details is where and how a dispatched agent will run, resolved by the hook
// with the rules dispatch uses (internal/dispatchplan). Resolution is best
// effort: an empty field is unknown or does not apply, and the phone omits
// its row. Every field is shown by the phone, so every field is hashed.
type Details struct {
	// Project is the target project's name (basename of its root) and Dir
	// the dispatch dir, "~"-abbreviated. DirSource says where Dir came from
	// ("flag", "agent config", "current dir").
	Project   string `json:"project"`
	Dir       string `json:"dir"`
	DirSource string `json:"dir_source"`
	// AskingProject is the asking window's project; OtherProject is set when
	// the target is a different project.
	AskingProject string `json:"asking_project"`
	OtherProject  bool   `json:"other_project"`
	// Agent is the agent that will launch; AgentSource where it resolved
	// from ("global", "project <name>", "built-in", "issue labels", ...).
	Agent       string `json:"agent"`
	AgentSource string `json:"agent_source"`
	// Model is the model ("" = default) and ModelSource where it came from.
	Model       string `json:"model"`
	ModelSource string `json:"model_source"`
	// Backend is the agentctl backend ("" = none, plain Claude).
	Backend string `json:"backend"`
	// Harness is set only when it is not claude.
	Harness string `json:"harness"`
	// Account is the Claude account as "name (label)", "" without accounts.
	Account string `json:"account"`
	// Mode is "issue #N", "review PR #N" or "ad-hoc"; Worktree is
	// "worktree" or "no worktree"; PermissionMode is the claude
	// --permission-mode.
	Mode           string `json:"mode"`
	Worktree       string `json:"worktree"`
	PermissionMode string `json:"permission_mode"`
	// Template is the prompt template a dispatch runs (`dispatch --template`)
	// or a template command changes; "" otherwise.
	Template string `json:"template"`
	// Unparsed is set when the approval gate matched dispatch text that is
	// not a top-level invocation (inside an interpreter heredoc, a -c
	// string, eval text): no field could be read from a real argv, so every
	// other field is empty and the phone and popup show only a warning and
	// the raw command.
	Unparsed bool `json:"unparsed"`
	// Issue is the GitHub issue of a `dispatch --issue N`, fetched for the
	// approval; nil for every other dispatch and for older hooks.
	Issue *IssueInfo `json:"issue_info"`
	// Host is the paired remote host a `dispatch --host` runs on; "" for a
	// dispatch on this machine. The other fields are then the plan the host
	// resolved (POST /v1/remote/dispatch/plan).
	Host string `json:"host"`
	// Unavailable is the short reason the host's plan could not be read
	// ("homelab unreachable"); the approval still asks.
	Unavailable string `json:"unavailable"`
}

// IssueInfo is what the approval shows of the issue a `dispatch --issue N`
// works on. Every string is cleaned of terminal control sequences by the
// hook; the phone escapes it as text.
type IssueInfo struct {
	// Title, State ("OPEN", "CLOSED") and Labels come from GitHub; empty
	// when Unavailable is set.
	Title  string   `json:"title"`
	State  string   `json:"state"`
	Labels []string `json:"labels"`
	// Unavailable is the short reason the issue could not be fetched
	// (timeout, gh error, offline); the approval still asks.
	Unavailable string `json:"unavailable"`
	// SpecKey and SpecBytes name the repo-scoped ticket spec entry the
	// launch injects (first 8KB), and its injected size; "" when none.
	SpecKey   string `json:"spec_key"`
	SpecBytes int    `json:"spec_bytes"`
	// PromptLines is the line count of the composed prompt (issue and
	// spec) before it was capped for display; Truncated is set when the
	// prompt shown was cut.
	PromptLines int  `json:"prompt_lines"`
	Truncated   bool `json:"truncated"`
}

// Closed reports whether the issue is closed.
func (i *IssueInfo) Closed() bool { return i != nil && strings.EqualFold(i.State, "closed") }

// Cancel withdraws a remote approval (the laptop answered, or the hook gave
// up). Closing the connection has the same effect.
type Cancel struct {
	Op     string `json:"op"`
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// Decision is the single line serve writes back on the approval's
// connection. Error is set instead when serve refused the request.
type Decision struct {
	Decision      string `json:"decision,omitempty"`
	Device        string `json:"device,omitempty"`
	PayloadSHA256 string `json:"payload_sha256,omitempty"`
	Error         string `json:"error,omitempty"`
}

// PingInfo is serve's answer to a ping: who is listening.
type PingInfo struct {
	PID   int              `json:"pid"`
	Build buildid.Identity `json:"build"`
}

// canonicalPayload is what the phone shows and what the payload hash covers.
// Field order is fixed by the struct, and nothing is omitted, so the JSON is
// canonical.
type canonicalPayload struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"`
	AskingAgent string  `json:"asking_agent"`
	Session     string  `json:"session"`
	WindowID    string  `json:"window_id"`
	TargetAgent string  `json:"target_agent"`
	Issue       int     `json:"issue"`
	Prompt      string  `json:"prompt"`
	Command     string  `json:"command"`
	Details     Details `json:"details"`
}

// PayloadHash is the SHA-256 (hex) of the canonical JSON of the fields the
// phone shows. An answer must carry the hash of exactly what was shown.
func PayloadHash(r Request) string {
	b, _ := json.Marshal(canonicalPayload{
		ID: r.ID, Kind: r.Kind, AskingAgent: r.AskingAgent, Session: r.Session, WindowID: r.WindowID,
		TargetAgent: r.TargetAgent, Issue: r.Issue, Prompt: r.Prompt, Command: r.Command, Details: r.Details,
	})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Validate checks a request's shape (serve applies it to everything it
// receives; the hook applies it before sending).
func (r Request) Validate() error {
	switch {
	case !ValidID(r.ID):
		return errors.New("invalid approval id")
	case r.Kind != KindDispatch && r.Kind != KindBash && r.Kind != KindCron && r.Kind != KindTemplate:
		return fmt.Errorf("invalid approval kind %q", r.Kind)
	case r.Command == "":
		return errors.New("empty command")
	case r.Deadline.IsZero():
		return errors.New("missing deadline")
	}
	return nil
}

// Approval is one open remote approval on the hook side.
type Approval struct {
	conn net.Conn
	r    *bufio.Reader
	id   string
	hash string

	once sync.Once
}

// Start sends req on conn and returns the open approval. conn is owned by the
// approval from here on, also on error.
func Start(conn net.Conn, req Request) (*Approval, error) {
	req.Op = OpRequest
	if err := req.Validate(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	b, err := json.Marshal(req)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("encoding approval request: %w", err)
	}
	if len(b) >= MaxMessageBytes {
		_ = conn.Close()
		return nil, errors.New("approval request too large")
	}
	_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write(append(b, '\n')); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("sending approval request: %w", err)
	}
	_ = conn.SetWriteDeadline(time.Time{})
	return &Approval{conn: conn, r: bufio.NewReaderSize(conn, 4096), id: req.ID, hash: PayloadHash(req)}, nil
}

// ID returns the approval's ID.
func (a *Approval) ID() string { return a.id }

// Wait blocks for the single decision line. It returns an error for anything
// but a well-formed allow or deny bound to this approval's payload hash: a
// closed connection, a refusal, garbage, or a hash mismatch. Callers must
// treat every error as "no remote answer", never as allow.
func (a *Approval) Wait() (Decision, error) {
	line, err := ReadLine(a.r)
	if err != nil {
		return Decision{}, fmt.Errorf("reading remote decision: %w", err)
	}
	var d Decision
	if err := json.Unmarshal(line, &d); err != nil {
		return Decision{}, fmt.Errorf("decoding remote decision: %w", err)
	}
	if d.Error != "" {
		return Decision{}, fmt.Errorf("serve refused the approval: %s", d.Error)
	}
	if d.Decision != Allow && d.Decision != Deny {
		return Decision{}, fmt.Errorf("invalid remote decision %q", d.Decision)
	}
	if d.PayloadSHA256 != a.hash {
		return Decision{}, errors.New("remote decision is for a different payload")
	}
	return d, nil
}

// Cancel tells serve the approval is over (best effort) and closes the
// connection. Safe to call more than once and concurrently with Wait.
func (a *Approval) Cancel(reason string) {
	a.once.Do(func() {
		b, _ := json.Marshal(Cancel{Op: OpCancel, ID: a.id, Reason: reason})
		_ = a.conn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
		_, _ = a.conn.Write(append(b, '\n'))
		_ = a.conn.Close()
	})
}

// Close closes the connection without a cancel line.
func (a *Approval) Close() {
	a.once.Do(func() { _ = a.conn.Close() })
}

// ReadLine reads one newline-terminated line of at most MaxMessageBytes.
func ReadLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		buf = append(buf, chunk...)
		if len(buf) > MaxMessageBytes {
			return nil, errors.New("message too large")
		}
		if !isPrefix {
			return buf, nil
		}
	}
}
