package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/cleanup"
	"github.com/blsmth/agentctl/internal/tmux"
	"github.com/blsmth/agentctl/internal/windowstate"
)

type lastMsgStub struct {
	out   string
	err   error
	calls int
}

func (s *lastMsgStub) Complete(_ context.Context, _ string) (string, error) {
	s.calls++
	return s.out, s.err
}

func TestSweepBareLastMessage(t *testing.T) {
	tests := []struct {
		name       string
		text       string
		textErr    error
		llm        *lastMsgStub
		useLLM     bool
		wantClosed bool
		wantAction string
		wantCalls  int
		wantHeur   bool
	}{
		{"heuristic question", "Done.\n\nWhich database should I use?", nil, &lastMsgStub{}, true, false, "asked: ", 0, false},
		{"llm yes", "I finished the refactor; tell me when ready.", nil, &lastMsgStub{out: "YES | wants go-ahead to merge"}, true, false, "asked: wants go-ahead to merge", 1, false},
		{"llm no", "All done, tests pass.", nil, &lastMsgStub{out: "NO"}, true, true, "", 1, false},
		{"llm error", "All done.", nil, &lastMsgStub{err: errors.New("boom")}, true, false, "could not check last message: LLM error: boom", 1, false},
		{"unreadable transcript", "", errors.New("transcript unreadable"), &lastMsgStub{}, true, false, "could not check last message: transcript unreadable", 0, false},
		{"tool_use only", "", nil, &lastMsgStub{}, true, true, "", 0, false},
		{"no llm heuristic no", "All done.", nil, nil, false, true, "", 0, true},
		{"no llm heuristic yes", "Should I continue?", nil, nil, false, false, "asked: ", 0, true},
	}
	for _, tt := range tests {
		for _, dry := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/dry=%v", tt.name, dry), func(t *testing.T) {
				if tt.llm != nil {
					tt.llm.calls = 0
				}
				states := map[string]windowstate.WindowState{
					"@1": {State: "idle", Mode: "bare", TurnCount: 2, SessionID: "S", LogPath: "/x.jsonl"},
				}
				var closed []string
				heur := false
				d := sweepDeps{
					Windows:   func() []tmux.WindowInfo { return []tmux.WindowInfo{{ID: "@1", Name: "a"}} },
					States:    func() map[string]windowstate.WindowState { return states },
					ReadState: func(id string) (windowstate.WindowState, bool) { ws, ok := states[id]; return ws, ok },
					Capture:   func(string) string { return "" },
					Agent:     func(string) (string, string) { return "", "" },
					DirExists: func(string) bool { return false },
					BranchPR:  func(string) cleanup.PRInfo { return cleanup.PRInfo{} },
					CloseWindow: func(id string) error {
						closed = append(closed, id)
						return nil
					},
					Reclaim:       func(*cleanup.Candidate) { t.Fatal("no worktrees") },
					CheckLastMsg:  true,
					HeuristicOnly: func() { heur = true },
					LastMsg:       lastMsgDeps{Text: func(string) (string, error) { return tt.text, tt.textErr }},
				}
				if tt.useLLM {
					d.LastMsg.LLM = tt.llm
				}
				rep := runSweep(d, "s", "@9", SweepOptions{IncludeBare: true, DryRun: dry})
				gotClosed := len(rep.Closed) == 1
				if gotClosed != tt.wantClosed {
					t.Fatalf("dry=%v closed rows = %+v attention = %+v", dry, rep.Closed, rep.Attention)
				}
				if !dry && (len(closed) == 1) != tt.wantClosed {
					t.Errorf("killed = %v", closed)
				}
				if !tt.wantClosed {
					if len(rep.Attention) != 1 || !strings.HasPrefix(rep.Attention[0].Detail, tt.wantAction) {
						t.Errorf("attention = %+v, want prefix %q", rep.Attention, tt.wantAction)
					}
				}
				if tt.useLLM && tt.llm.calls != tt.wantCalls {
					t.Errorf("LLM calls = %d, want %d", tt.llm.calls, tt.wantCalls)
				}
				if heur != tt.wantHeur {
					t.Errorf("heuristicOnly = %v, want %v", heur, tt.wantHeur)
				}
			})
		}
	}
}

func TestSweepAttentionFlagKeepsWindow(t *testing.T) {
	states := map[string]windowstate.WindowState{
		"@1": {State: "idle", Mode: "bare", TurnCount: 2, SessionID: "S",
			Attention: &windowstate.Attention{Reason: windowstate.AttentionQuestion, Detail: "Ship it?"}},
		"@2": {State: "idle", Done: true,
			Attention: &windowstate.Attention{Reason: windowstate.AttentionQuestion, Detail: "Which?"}},
	}
	d := sweepDeps{
		Windows:      func() []tmux.WindowInfo { return []tmux.WindowInfo{{ID: "@1", Name: "a"}, {ID: "@2", Name: "b"}} },
		States:       func() map[string]windowstate.WindowState { return states },
		ReadState:    func(id string) (windowstate.WindowState, bool) { ws, ok := states[id]; return ws, ok },
		Capture:      func(string) string { return "" },
		Agent:        func(string) (string, string) { return "", "" },
		DirExists:    func(string) bool { return false },
		CloseWindow:  func(string) error { t.Fatal("must not close"); return nil },
		Reclaim:      func(*cleanup.Candidate) { t.Fatal("must not reclaim") },
		CheckLastMsg: true,
		LastMsg:      lastMsgDeps{Text: func(string) (string, error) { t.Fatal("flagged window must not be checked"); return "", nil }},
	}
	rep := runSweep(d, "s", "@9", SweepOptions{IncludeBare: true})
	if len(rep.Attention) != 2 || rep.Attention[0].Detail != "asked: Ship it?" {
		t.Errorf("attention = %+v", rep.Attention)
	}
}

func TestParseLastMsgReply(t *testing.T) {
	tests := []struct {
		in      string
		ask, ok bool
		sum     string
	}{
		{"YES | wants approval", true, true, "wants approval"},
		{"yes wants approval", true, true, "wants approval"},
		{"**NO**", false, true, ""},
		{"NO | just a report", false, true, ""},
		{"maybe", false, false, ""},
		{"", false, false, ""},
	}
	for _, tt := range tests {
		ask, sum, ok := parseLastMsgReply(tt.in)
		if ask != tt.ask || ok != tt.ok || sum != tt.sum {
			t.Errorf("%q = %v %q %v", tt.in, ask, sum, ok)
		}
	}
}

func TestLastMsgPromptTail(t *testing.T) {
	p := lastMsgPrompt(strings.Repeat("a", 5000) + "END")
	if strings.Count(p, "a") > lastMsgTailRunes+50 || !strings.Contains(p, "END") {
		t.Errorf("prompt not tailed: %d a's", strings.Count(p, "a"))
	}
}

func TestSweepBareNewTurnDuringChecks(t *testing.T) {
	reads := 0
	d := sweepDeps{
		Windows: func() []tmux.WindowInfo { return []tmux.WindowInfo{{ID: "@1", Name: "a"}} },
		States: func() map[string]windowstate.WindowState {
			return map[string]windowstate.WindowState{"@1": {State: "idle", Mode: "bare", TurnCount: 2, SessionID: "S"}}
		},
		ReadState: func(string) (windowstate.WindowState, bool) {
			reads++
			tc := 2
			if reads > 1 { // the recheck sees a newer turn
				tc = 3
			}
			return windowstate.WindowState{State: "idle", Mode: "bare", TurnCount: tc, SessionID: "S"}, true
		},
		Capture:      func(string) string { return "" },
		Agent:        func(string) (string, string) { return "", "" },
		DirExists:    func(string) bool { return false },
		CloseWindow:  func(string) error { t.Fatal("must not close"); return nil },
		Reclaim:      func(*cleanup.Candidate) { t.Fatal("must not reclaim") },
		CheckLastMsg: true,
		LastMsg:      lastMsgDeps{Text: func(string) (string, error) { return "All done.", nil }},
	}
	rep := runSweep(d, "s", "@9", SweepOptions{IncludeBare: true})
	if len(rep.Closed) != 0 || len(rep.Attention) != 1 || !strings.Contains(rep.Attention[0].Detail, "new turn during sweep") {
		t.Errorf("closed %+v attention %+v", rep.Closed, rep.Attention)
	}
}
