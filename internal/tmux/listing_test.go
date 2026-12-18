package tmux

import (
	"reflect"
	"testing"
)

func TestParseListing(t *testing.T) {
	const raw = "agentctl-a\t/a\t@1\t/a\tshell\n" +
		"agentctl-a\t/a\t@2\t/a/w\t⠋ worker one\n" +
		"agentctl-a\t/a\t@2\t/elsewhere\t⠋ worker one\n" + // second pane of @2
		"agentctl-b\t/b\t@2\t/a/w\t⠋ worker one\n" + // @2 linked into b
		"agentctl-b\t/b\t@3\t/My Projects/x\tname\twith tab\n" +
		"agentctl-hub\t/h\t@9\t/h\tfleet-list\n" +
		"agentctl-mobileview-7\t/a\t@1\t/a\tshell\n" +
		"bad line\n"
	got := parseListing(raw)
	wantSessions := []SessionInfo{{Name: "agentctl-a", Path: "/a"}, {Name: "agentctl-b", Path: "/b"}, {Name: "agentctl-hub", Path: "/h"}}
	if !reflect.DeepEqual(got.Sessions, wantSessions) {
		t.Fatalf("sessions = %+v", got.Sessions)
	}
	want := map[string][]WindowInfo{
		"agentctl-a":   {{ID: "@1", Path: "/a", Name: "shell"}, {ID: "@2", Path: "/a/w", Name: "⠋ worker one"}},
		"agentctl-b":   {{ID: "@2", Path: "/a/w", Name: "⠋ worker one"}, {ID: "@3", Path: "/My Projects/x", Name: "name\twith tab"}},
		"agentctl-hub": {{ID: "@9", Path: "/h", Name: "fleet-list"}},
	}
	if !reflect.DeepEqual(got.Windows, want) {
		t.Fatalf("windows = %+v", got.Windows)
	}
}

func TestParseListingEmpty(t *testing.T) {
	got := parseListing("")
	if len(got.Sessions) != 0 || len(got.Windows) != 0 {
		t.Fatalf("got %+v", got)
	}
}
