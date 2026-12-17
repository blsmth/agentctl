package hosts

import (
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/fleet"
)

func TestClean(t *testing.T) {
	tests := []struct{ name, in, one, multi string }{
		{"plain", "go-engineer", "go-engineer", "go-engineer"},
		{"csi", "a\x1b[2Jb\x1b[31mc", "abc", "abc"},
		{"osc bel", "x\x1b]0;title\x07y", "xy", "xy"},
		{"osc st", "x\x1b]52;c;AAAA\x1b\\y", "xy", "xy"},
		{"bel and bs", "a\x07b\x08c", "abc", "abc"},
		{"c1", "a\u009bb\u0085c", "abc", "abc"},
		{"newline tab cr", "a\nb\tc\r", "a b c ", "a\nb\tc"},
		{"unicode kept", "héllo ✻ 日本", "héllo ✻ 日本", "héllo ✻ 日本"},
		{"del", "a\x7fb", "ab", "ab"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Clean(tc.in); got != tc.one {
				t.Errorf("Clean = %q, want %q", got, tc.one)
			}
			if got := CleanText(tc.in); got != tc.multi {
				t.Errorf("CleanText = %q, want %q", got, tc.multi)
			}
		})
	}
}

func TestCleanStringsWalksEveryField(t *testing.T) {
	w := fleet.Window{Agent: "a\x1b[31m", Title: "t\x07", Label: "l\x1b]0;x\x07", AttentionDetail: "d\x9b"}
	CleanStrings(&w)
	if w.Agent != "a" || w.Title != "t" || w.Label != "l" || w.AttentionDetail != "d" {
		t.Fatalf("window = %+v", w)
	}
	if strings.ContainsAny(w.Agent+w.Title+w.Label, "\x1b\x07") {
		t.Fatal("escape left")
	}
}
