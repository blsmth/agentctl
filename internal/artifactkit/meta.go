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
	// Sparks lists the "<block>.<item>" KPI items whose spark render wrote, so
	// the next compare extends only those and never an author's own spark.
	Sparks []string `json:"sparks,omitempty"`
	// Tables is the per-table new/changed/gone summary, by block index.
	Tables map[string]MetaTable `json:"tables,omitempty"`
}

// MetaTable is how a table's rows differ from the compared revision, by the
// table's row_key.
type MetaTable struct {
	New     []string `json:"new"`
	Changed []string `json:"changed"`
	Gone    int      `json:"gone"`
}

// MetaCompare is the revision a page was compared with.
type MetaCompare struct {
	Rev int `json:"rev"`
	// Date is when the compared revision's data was taken (its spec date, else
	// when it was published); empty when neither is known.
	Date string `json:"date,omitempty"`
}

// WithoutMeta returns the spec without its top-level _meta, and whether there
// was one. Anything else (including input that is not a JSON object, which
// Validate reports) comes back unchanged.
func WithoutMeta(data []byte) ([]byte, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var top map[string]any
	if err := dec.Decode(&top); err != nil {
		return data, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return data, false
	}
	if _, ok := top[MetaKey]; !ok {
		return data, false
	}
	delete(top, MetaKey)
	out, err := json.Marshal(top)
	if err != nil {
		return data, false
	}
	return out, true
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
