package artifactkit

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

func TestWithMeta(t *testing.T) {
	at := time.Date(2026, 12, 9, 14, 7, 31, 999, time.FixedZone("x", -5*3600))
	tests := []struct {
		name, in string
		m        Meta
		want     map[string]any
	}{
		{"fresh", `{"title":"T","big":12345678901234567890}`, Meta{Rev: 1, Published: at},
			map[string]any{"rev": json.Number("1"), "published": "2026-12-09T19:07:31Z"}},
		{"note", `{"title":"T"}`, Meta{Rev: 4, Note: "n", Published: at},
			map[string]any{"rev": json.Number("4"), "note": "n", "published": "2026-12-09T19:07:31Z"}},
		{"forged meta is replaced", `{"_meta":{"rev":99,"bogus":1}}`, Meta{Rev: 2, Published: at},
			map[string]any{"rev": json.Number("2"), "published": "2026-12-09T19:07:31Z"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := WithMeta([]byte(tt.in), tt.m)
			if err != nil {
				t.Fatal(err)
			}
			dec := json.NewDecoder(bytes.NewReader(out))
			dec.UseNumber()
			var got map[string]any
			if err := dec.Decode(&got); err != nil {
				t.Fatal(err)
			}
			gm, _ := got["_meta"].(map[string]any)
			if len(gm) != len(tt.want) {
				t.Fatalf("_meta = %v, want %v", gm, tt.want)
			}
			for k, v := range tt.want {
				if gm[k] != v {
					t.Errorf("_meta.%s = %v, want %v", k, gm[k], v)
				}
			}
			if big, ok := got["big"]; ok && big != json.Number("12345678901234567890") {
				t.Errorf("number changed: %v", big)
			}
		})
	}
}

func TestWithMetaErrors(t *testing.T) {
	for _, in := range []string{`nope`, `[1]`, `{} {}`, `null`} {
		if _, err := WithMeta([]byte(in), Meta{Rev: 1}); err == nil {
			t.Errorf("WithMeta(%q) = nil error", in)
		}
	}
}

func TestWithoutMeta(t *testing.T) {
	tests := []struct {
		name, in string
		had      bool
	}{
		{"stamped", `{"title":"T","_meta":{"rev":3,"bogus":1}}`, true},
		{"null", `{"title":"T","_meta":null}`, true},
		{"none", `{"title":"T"}`, false},
		{"not json", `x`, false},
		{"array", `[1]`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, had := WithoutMeta([]byte(tt.in))
			if had != tt.had {
				t.Fatalf("had = %v", had)
			}
			if !had {
				if string(out) != tt.in {
					t.Errorf("changed input: %s", out)
				}
				return
			}
			if string(out) != `{"title":"T"}` {
				t.Errorf("out = %s", out)
			}
		})
	}
}
