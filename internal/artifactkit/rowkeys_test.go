package artifactkit

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestRowKeysAgreeWithKitJS holds keyOf to the table testdata/rowkeys.json,
// which dashboard.js checks kit.js's rowKey against: the page marks rows by
// the keys render writes into _meta, so the two must agree.
func TestRowKeysAgreeWithKitJS(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(kitDir, "testdata", "rowkeys.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name string          `json:"name"`
		Cell json.RawMessage `json:"cell"`
		Key  *string         `json:"key"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			dec := json.NewDecoder(bytes.NewReader(c.Cell))
			dec.UseNumber() // as decodeSpec does
			var cell any
			if err := dec.Decode(&cell); err != nil {
				t.Fatal(err)
			}
			got, ok := keyOf(cell)
			switch {
			case c.Key == nil && ok:
				t.Errorf("keyOf(%s) = %q, want no key", c.Cell, got)
			case c.Key != nil && (!ok || got != *c.Key):
				t.Errorf("keyOf(%s) = %q, %v; want %q", c.Cell, got, ok, *c.Key)
			}
		})
	}
}
