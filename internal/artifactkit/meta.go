package artifactkit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// MetaKey is the reserved top-level spec field that only `artifact render`
// writes. The page's header shows it as the revision line.
const MetaKey = "_meta"

// Meta is the revision stamp render writes into a published page.
type Meta struct {
	Rev       int       `json:"rev"`
	Note      string    `json:"note,omitempty"`
	Published time.Time `json:"published"`
	// Compare names the revision a page is compared with (written by the
	// compare step, not by WithMeta's callers).
	Compare *MetaCompare `json:"compare,omitempty"`
}

// MetaCompare is the revision a page was compared with.
type MetaCompare struct {
	Rev  int       `json:"rev"`
	Date time.Time `json:"date"`
}

// HasMeta reports whether a spec's top level already carries _meta. Input that
// is not a JSON object reports false; Validate reports that problem.
func HasMeta(data []byte) bool {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return false
	}
	_, ok := top[MetaKey]
	return ok
}

// WithMeta returns the spec with _meta set to m, replacing any existing value
// so an author cannot forge it. The rest of the spec is kept (numbers
// verbatim; key order is not preserved, which the embedded JSON does not need).
func WithMeta(data []byte, m Meta) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var top map[string]any
	if err := dec.Decode(&top); err != nil {
		return nil, fmt.Errorf("reading spec to stamp _meta: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("reading spec to stamp _meta: unexpected data after the JSON object")
	}
	if top == nil {
		return nil, errors.New("reading spec to stamp _meta: spec is not a JSON object")
	}
	m.Published = m.Published.UTC().Truncate(time.Second)
	top[MetaKey] = m
	out, err := json.Marshal(top)
	if err != nil {
		return nil, fmt.Errorf("encoding spec with _meta: %w", err)
	}
	return out, nil
}
