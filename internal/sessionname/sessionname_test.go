package sessionname

import (
	"testing"

	"github.com/blsmth/agentctl/internal/paths"
)

func TestRecordLookup(t *testing.T) {
	paths.Init(t.TempDir())

	if got := Lookup("sess-1"); got != "" {
		t.Fatalf("Lookup before Record = %q, want empty", got)
	}
	if err := Record("sess-1", "agent-go-engineer-issue-42"); err != nil {
		t.Fatal(err)
	}
	if got := Lookup("sess-1"); got != "agent-go-engineer-issue-42" {
		t.Errorf("Lookup = %q", got)
	}
	// Unsafe IDs and empty names are ignored.
	if err := Record("../evil", "x"); err != nil || Lookup("../evil") != "" {
		t.Error("path-traversal ID must be ignored")
	}
	if err := Record("sess-2", ""); err != nil || Lookup("sess-2") != "" {
		t.Error("empty name must not be recorded")
	}
}

func TestRecordLookupNick(t *testing.T) {
	paths.Init(t.TempDir())

	if got := LookupNick("sess-1"); got != "" {
		t.Fatalf("LookupNick before RecordNick = %q, want empty", got)
	}
	if err := Record("sess-1", "agent-go-engineer-issue-42-proud-raven"); err != nil {
		t.Fatal(err)
	}
	if got := LookupNick("sess-1"); got != "" {
		t.Errorf("a recorded name is not a nick: LookupNick = %q", got)
	}
	if err := RecordNick("sess-1", "proud-raven"); err != nil {
		t.Fatal(err)
	}
	if got := LookupNick("sess-1"); got != "proud-raven" {
		t.Errorf("LookupNick = %q", got)
	}
	if got := Lookup("sess-1"); got != "agent-go-engineer-issue-42-proud-raven" {
		t.Errorf("RecordNick overwrote the name: Lookup = %q", got)
	}
	if err := RecordNick("../evil", "x-y"); err != nil || LookupNick("../evil") != "" {
		t.Error("path-traversal ID must be ignored")
	}
}
