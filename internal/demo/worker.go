package demo

import (
	"time"

	"github.com/blsmth/agentctl/internal/windowstate"
)

// workerStartPause is how long a dispatched worker shows its empty start
// screen before the prompt is submitted.
const workerStartPause = 700 * time.Millisecond

// playWorker plays a worker script in a dispatched fake claude: the prompt
// is submitted (UserPromptSubmit), the window gets the script's short title,
// the entries play with the real hooks, and the script ends in its end
// state. Last, the ended record is written for turns waiting on this
// script.
func (p *pane) playWorker(s WorkerScript, prompt string) {
	shown := stubPrompt(prompt)
	p.mu.Lock()
	p.beginTurnLocked(Entry{User: shown})
	p.mu.Unlock()
	p.submit(shown)
	if s.Title != "" {
		title, kind := s.Title, s.Kind
		p.hooks.Record(func(ws *windowstate.WindowState) {
			ws.ShortTitle = windowstate.ShortTitle{Title: title, Kind: kind, At: p.now(), Final: true}
		})
	}
	p.playEntries(s.Entries)
	if s.PR > 0 {
		p.openPR(s.PR)
	}
	switch s.End {
	case "blocked":
		p.blockTurn(s.Permission)
	default:
		p.finishTurn()
		if s.End == "idle" {
			// Stop marks a dispatched window done (✓); idle means the
			// worker stopped short of that, waiting for a reply.
			p.hooks.Record(func(ws *windowstate.WindowState) {
				ws.Done, ws.TurnDone, ws.Seen = false, false, true
			})
		}
	}
	_ = writeEnded(p.spec.Storyboard, workerEnded{
		Key: s.Key, Agent: s.Agent, Project: p.spec.Project, End: s.End,
		Result: lastSay(s.Entries), PR: s.PR,
	})
}

// openPR records the PR the worker opened: the transcript's pr-link record
// and the window's PR fields, which is what agentctl reads from a real
// session.
func (p *pane) openPR(n int) {
	if p.spec.Storyboard != "" {
		// gh sees the PR from now on (unless the script's own `gh pr
		// create` already opened it).
		_ = openPRRecord(p.spec.Storyboard, p.spec.Project, n, gitBranch(p.spec.WorkDir), p.spec.Window.Title)
	}
	if p.appendLog != nil && p.spec.LogPath != "" && len(p.spec.SessionID) >= 8 {
		if data, err := (&Transcript{PR: n}).JSONL(p.logMeta(0)); err == nil {
			p.appendLog(p.spec.LogPath, data)
		}
	}
	url := PRURL(p.spec.Project, n)
	p.hooks.Record(func(ws *windowstate.WindowState) {
		ws.PRNumber, ws.PRURL = n, url
	})
}

// blockTurn ends the script at a permission dialog: PreToolUse fires for
// the pending call, the pane draws Claude Code's dialog and the
// permission_prompt Notification fires, which marks the window blocked.
func (p *pane) blockTurn(perm *Permission) {
	if perm == nil {
		perm = &Permission{Title: "Bash command"}
	}
	tool := pendingToolOf(perm)
	p.sleep(toolDelay)
	pre := p.hookPayload("PreToolUse")
	pre["tool_name"] = tool
	pre["tool_input"] = map[string]any{"command": perm.Command, "description": perm.Description}
	pre["tool_use_id"] = "toolu_demo_blocked"
	p.hooks.Fire("hook-pre-tool", pre)
	p.mu.Lock()
	p.turn.blocked = true
	p.mu.Unlock()
	p.draw()
	n := p.hookPayload("Notification")
	n["notification_type"] = "permission_prompt"
	n["message"] = "Claude needs your permission to use " + tool
	p.hooks.Fire("hook-notify", n)
}

// pendingToolOf is the tool a permission dialog asks about: Bash for the
// "Bash command" dialog, else the dialog's title.
func pendingToolOf(perm *Permission) string {
	if perm.Title == "" || perm.Title == "Bash command" {
		return "Bash"
	}
	return perm.Title
}
