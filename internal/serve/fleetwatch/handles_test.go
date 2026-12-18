package fleetwatch

import (
	"testing"

	"github.com/blsmth/agentctl/internal/closedlog"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/state"
)

func rowWithID(id string, shell bool) fleet.Row {
	return fleet.Row{AgentState: state.AgentState{SessionID: id}, Shell: shell}
}

// TestKnownIDsHandlesMatchIndex: handles from the live-only path equal
// fleet.NewIndex's HandleFor, including prefix collisions, short and
// duplicate IDs, and a session both live and closed.
func TestKnownIDsHandlesMatchIndex(t *testing.T) {
	groups := []fleet.Group{
		{Session: "a", Rows: []fleet.Row{
			rowWithID("abcd1111-aaaa", false),
			rowWithID("abcd1112-bbbb", false),
			rowWithID("ab", false), // shorter than MinHandle
			rowWithID("", false),   // launching
			rowWithID("shellshell-1", true),
			rowWithID("ffff0000", false),
		}},
		{Session: "b", Rows: []fleet.Row{
			rowWithID("abcd1111-aaaa", false), // duplicate live ID
			rowWithID("0123456789", false),
		}},
	}
	closed := []closedlog.Record{
		{SessionID: "abcd1111-aaaa"},    // live and closed
		{SessionID: "abcd1111-aaab"},    // collides with a live ID past 8 chars
		{SessionID: "0123456789abcdef"}, // longer than a live ID it prefixes
		{SessionID: ""},                 // legacy record
		{SessionID: "shellshell-1x"},    // closed neighbour of a shell ID (not live-known)
		{SessionID: "ffff0000"},         // same as a live ID
		{SessionID: "zzzz"},
	}
	ix := fleet.NewIndex(groups, closed)
	known := knownIDs(groups, closed)
	for _, g := range groups {
		for _, r := range g.Rows {
			if got, want := fleet.Handle(r.SessionID, known), ix.HandleFor(r.SessionID); got != want {
				t.Errorf("handle for %q = %q, want %q", r.SessionID, got, want)
			}
		}
	}
}
