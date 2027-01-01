package cmd

import (
	"errors"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/state"
)

func TestKillResolved(t *testing.T) {
	g := fleet.Group{Session: "agentctl-p", Project: "p", RuntimeDir: "/rt"}
	remote := fleet.Group{Session: "agentctl-r", Project: "r", Host: "homelab"}
	mk := func(win, sid, nk string, grp fleet.Group, closed bool) statusRow {
		return statusRow{row: fleet.Row{AgentState: state.AgentState{WindowID: win, SessionID: sid}}, group: grp, meta: fleet.Meta{Nick: nk}, closed: closed}
	}
	rows := []statusRow{
		mk("@1", "sid-1", "proud-raven", g, false),
		mk("@2", "", "tidy-tulip", g, false),
		mk("@3", "", "calm-otter", g, false),
		mk("@4", "", "calm-otter", g, false),
		mk("@5", "", "quiet-heron", g, true),
		mk("@6", "", "brave-finch", remote, false),
	}
	ix := fleet.NewIndex(nil, nil)

	tests := []struct {
		name     string
		ref      string
		wantKill string // window killed via KillWindowIn
		wantName string // name killed via the legacy fallback
		wantKids string
		wantErr  string
	}{
		{"by nick", "proud-raven", "@1", "", "@1", ""},
		{"by window ID", "@2", "@2", "", "", ""},
		{"unknown nick falls back then errors", "no-such", "", "no-such", "", "no live window matches"},
		{"window name keeps working", "go-engineer", "", "go-engineer", "", ""},
		{"closed-only nick", "quiet-heron", "", "", "", "closed session"},
		{"ambiguous nick", "calm-otter", "", "", "", "ambiguous"},
		{"remote nick never kills", "brave-finch", "", "brave-finch", "", "no live window matches"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var killed, name, kids string
			oldIn, oldAgent, oldKids := killInFn, killAgentFn, closeKidsFn
			t.Cleanup(func() { killInFn, killAgentFn, closeKidsFn = oldIn, oldAgent, oldKids })
			killInFn = func(session, rd, win string) error {
				if session != "agentctl-p" || rd != "/rt" {
					t.Errorf("session=%q rd=%q", session, rd)
				}
				killed = win
				return nil
			}
			killAgentFn = func(n string) error {
				name = n
				if tt.wantErr != "" {
					return errors.New("can't find window")
				}
				return nil
			}
			closeKidsFn = func(win, sid string) { kids = win }

			err := killResolved(rows, ix, tt.ref)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if killed != tt.wantKill || name != tt.wantName || kids != tt.wantKids {
				t.Errorf("killed=%q name=%q kids=%q, want %q %q %q", killed, name, kids, tt.wantKill, tt.wantName, tt.wantKids)
			}
		})
	}
}
