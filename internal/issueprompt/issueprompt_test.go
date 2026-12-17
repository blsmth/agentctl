package issueprompt

import (
	"strings"
	"testing"

	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/testenv"
)

func TestMain(m *testing.M) {
	testenv.Main(m)
}

func TestTask(t *testing.T) {
	spec := ctxstore.Entry{Key: "ticket-o__r-5-spec", Agent: "orch", Content: "spec body"}
	tests := []struct {
		name  string
		specs []ctxstore.Entry
		want  string
	}{
		{"no spec", nil, "## Issue #5: Title\n\nBody"},
		{"spec", []ctxstore.Entry{spec}, "## Issue #5: Title\n\nBody\n\n## Shared Context\n\n## Context: ticket-o__r-5-spec (from orch)\n\nspec body"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Task(5, "Title", "Body", tt.specs); got != tt.want {
				t.Errorf("Task = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestClean(t *testing.T) {
	tests := []struct {
		name      string
		in        string
		multiline bool
		want      string
	}{
		{"plain", "Fix the bug", false, "Fix the bug"},
		{"csi colour", "\x1b[31mred\x1b[0m title", false, "red title"},
		{"osc title set", "a\x1b]0;pwned\x07b", false, "ab"},
		{"osc 8 link", "\x1b]8;;https://evil\x1b\\click\x1b]8;;\x1b\\", false, "click"},
		{"esc sequence and bell", "x\x1by\x07z", false, "xz"},
		{"c1 csi", "a\u009b31mb", false, "a31mb"},
		{"bidi override", "abc‮def", false, "abcdef"},
		{"newline one-line", "a\nb", false, "a b"},
		{"newline kept", "a\r\nb\tc", true, "a\nb c"},
		{"invalid utf8", "a\xffb", false, "ab"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Clean(tt.in, tt.multiline); got != tt.want {
				t.Errorf("Clean(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestCap(t *testing.T) {
	if got, cut := Cap("short", 10); got != "short" || cut {
		t.Errorf("Cap short = %q, %v", got, cut)
	}
	long := strings.Repeat("é", 20) // 40 bytes
	got, cut := Cap(long, 11)
	if !cut {
		t.Fatal("Cap long: not cut")
	}
	head, _, _ := strings.Cut(got, "\n")
	if head != strings.Repeat("é", 5) {
		t.Errorf("Cap cut mid-rune or at the wrong place: %q", head)
	}
	if !strings.Contains(got, "truncated: 30 B more not shown") {
		t.Errorf("Cap marker missing: %q", got)
	}
}

func TestFormatSize(t *testing.T) {
	for in, want := range map[int]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KB", 3277: "3.2 KB"} {
		if got := FormatSize(in); got != want {
			t.Errorf("FormatSize(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestWithNote(t *testing.T) {
	tests := []struct{ prompt, note, want string }{
		{"P", "", "P"},
		{"P", "n", "P\n\n> note: n"},
		{"", "n", "> note: n"},
		{"", "", ""},
	}
	for _, tt := range tests {
		if got := WithNote(tt.prompt, tt.note); got != tt.want {
			t.Errorf("WithNote(%q, %q) = %q, want %q", tt.prompt, tt.note, got, tt.want)
		}
	}
}
