package hooks

import (
	"testing"

	"github.com/blsmth/agentctl/internal/windowstate"
)

func TestNoticeWho(t *testing.T) {
	ws := windowstate.WindowState{
		SessionID: "a3f9c0de-1111",
		MainPane:  "%34",
		AgentName: "go-engineer",
	}
	ws.ShortTitle.Title = "esc fix in hub"
	if got := alertHandle(windowstate.WindowState{}); got != "" {
		t.Errorf("handle without a session = %q", got)
	}
	if got := alertHandle(ws); got != "a3f9" {
		t.Errorf("handle = %q", got)
	}
}

func TestAlertTitleNeverShowsWindowID(t *testing.T) {
	if got, _ := alertTitle(windowstate.WindowState{}, "", "@7"); got != "session" {
		t.Errorf("title = %q", got)
	}
}
