package dispatchapproval

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	ctxstore "github.com/blsmth/agentctl/internal/context"
)

// kindHostDispatch marks a `dispatch --host` pin.
const kindHostDispatch = "host-dispatch"

// markerName is the file name of a marker of kind for windowID and args. A
// host dispatch pin gets its own name, so the plain approval the hook also
// records for the same words never overwrites it (or the other way round).
func markerName(windowID string, args []string, kind string) string {
	if kind == kindHostDispatch {
		return Key(windowID, args) + ".host"
	}
	return Key(windowID, args)
}

// HostDispatch is what a human approved for one `agentctl dispatch --host`:
// the repo, the agent, model and effort the popup named, and the text it
// showed (the ad-hoc prompt, or the issue's ticket spec). The CLI sends
// exactly this to the host instead of reading the context store or a
// template again, so nothing can change between the popup and the launch.
type HostDispatch struct {
	Repo   string `json:"repo"`
	Agent  string `json:"agent,omitempty"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	// Prompt is the ad-hoc prompt (a --prompt-key resolved, a --template
	// composed); "" for an issue dispatch.
	Prompt string `json:"prompt,omitempty"`
	// Spec is the issue's ticket spec the popup showed; nil for none.
	Spec *ctxstore.Entry `json:"spec,omitempty"`
	// Source is where the approval was given: "laptop" (the tmux popup) or
	// "phone".
	Source string `json:"source"`
}

// Hash is the hex SHA-256 of the approved payload (everything but Source),
// which the host records with the dispatch as the approval's
// payload_sha256.
func (h HostDispatch) Hash() string {
	h.Source = ""
	b, _ := json.Marshal(h)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// RecordHostDispatch stores what a human approved for one `agentctl
// dispatch --host` from windowID; args are the words after "dispatch", as
// the shell passes them.
func RecordHostDispatch(windowID string, args []string, p HostDispatch) error {
	data, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("encoding host dispatch pin: %w", err)
	}
	return record(windowID, args, marker{Window: windowID, Kind: kindHostDispatch, Payload: string(data)})
}

// ConsumeHostDispatch claims the payload RecordHostDispatch stored for a
// dispatch from windowID with args. Like Consume it succeeds once, and
// returns ErrNotApproved (or a wrapped error) when there is none, it was
// used, or it expired. A plain dispatch approval (Record) does not count.
func ConsumeHostDispatch(windowID string, args []string) (HostDispatch, error) {
	m, err := consume(windowID, args, kindHostDispatch)
	if err != nil {
		return HostDispatch{}, err
	}
	var p HostDispatch
	if err := json.Unmarshal([]byte(m.Payload), &p); err != nil || p.Repo == "" {
		return HostDispatch{}, ErrNotApproved
	}
	return p, nil
}
