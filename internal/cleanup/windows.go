package cleanup

import "fmt"

// SweepKind is ClassifyWindow's verdict category for one tmux window.
type SweepKind string

const (
	// SweepClose means the window is finished with nothing left to do.
	SweepClose SweepKind = "close"
	// SweepAction means the window needs the user.
	SweepAction SweepKind = "action"
	// SweepWorking means the window is mid-turn; leave it alone.
	SweepWorking SweepKind = "working"
	// SweepSkip means the window is never swept (self, shell,
	// untracked).
	SweepSkip SweepKind = "skip"
)

// SweepFacts is every observed fact ClassifyWindow needs. Like Facts, it
// carries no tmux/windowstate types; the caller gathers it.
type SweepFacts struct {
	// Window identity and exclusions.
	IsSelf      bool // resolved from TMUX_PANE, never from env session IDs
	NonAgent    bool // the shell window
	Tracked     bool // a windowstate record exists
	IncludeBare bool

	// Record state.
	State             string // "working", "blocked", "idle", "" (record)
	Done              bool
	Mode              string
	PendingTool       string
	PendingToolDetail string

	// Pane is what the pane text says: "awaiting", "busy", "idle", or ""
	// (unknown / unreadable). A definite pane verdict beats the record.
	Pane string

	Activity string // last activity line, for "waiting for input"

	// Attention is the record's raised "needs you" reason (windowstate
	// Attention.Reason: question, errors, message, approval, timeout), ""
	// when none; AttentionDetail is its detail. A window with one is never
	// closed.
	Attention       string
	AttentionDetail string

	// LastMsgAsk is set by the caller's last-message check of a bare close
	// candidate: a short summary of what the final assistant message asks the
	// human. LastMsgErr is why the check could not run ("transcript
	// unreadable", "LLM timed out"); the window is then kept.
	LastMsgAsk string
	LastMsgErr string

	// TurnCount is windowstate.TurnCount: completed turns, bumped by the
	// Stop hook. A bare window with zero was never used, so IncludeBare does
	// not treat it as finished.
	TurnCount int
	// LiveChildren counts live windows (any session) dispatched by this one
	// (spawned_by + spawned_by_session) in any state. Closing
	// the parent would cascade-close them (reconcile.Finish close_children).
	LiveChildren int

	// Worktree linkage. HasWorktree is true only when the recorded
	// worktree directory still exists; WT then holds its git/gh facts and
	// WTPR the open PR's number/URL (when WT.PR == PROpen).
	HasWorktree bool
	WT          Facts
	WTPR        PRInfo

	// Branch is the recorded branch; BranchPR is its PR lookup, used only
	// when there is no worktree.
	Branch   string
	BranchPR PRInfo
}

// SweepVerdict is ClassifyWindow's result.
type SweepVerdict struct {
	Kind SweepKind
	// Reason is why a window closes ("PR merged") or the status shown for
	// actions/working windows ("blocked", "idle").
	Reason string
	// Action is what the user must do. Set only for SweepAction.
	Action string
	// Worktree is true when closing must go through Reclaim (the window owns
	// a worktree); PreserveBranch mirrors Verdict.PreserveBranch.
	Worktree       bool
	Disposition    Disposition // Classify's disposition when Worktree
	PreserveBranch bool
}

// effectiveState resolves the window's real status: a definite pane verdict
// beats the record.
func effectiveState(f SweepFacts) string {
	switch f.Pane {
	case "awaiting":
		return "blocked"
	case "busy":
		return "working"
	case "idle":
		return "idle"
	}
	switch f.State {
	case "working", "blocked":
		return f.State
	}
	return "idle"
}

// ClassifyWindow decides one window's fate from facts alone. It never shells
// out; see Classify, which it reuses for windows that own a worktree.
func ClassifyWindow(f SweepFacts) SweepVerdict {
	if f.IsSelf {
		return SweepVerdict{Kind: SweepSkip, Reason: "this window"}
	}
	if f.NonAgent {
		return SweepVerdict{Kind: SweepSkip, Reason: "not an agent window"}
	}
	if !f.Tracked {
		return SweepVerdict{Kind: SweepSkip, Reason: "untracked"}
	}

	switch effectiveState(f) {
	case "working":
		return SweepVerdict{Kind: SweepWorking, Reason: "working"}
	case "blocked":
		action := "approve/answer prompt"
		if f.PendingTool != "" {
			action += ": " + f.PendingTool
			if f.PendingToolDetail != "" {
				action += " " + f.PendingToolDetail
			}
		}
		return SweepVerdict{Kind: SweepAction, Reason: "blocked", Action: action}
	}

	if f.Attention != "" {
		return SweepVerdict{Kind: SweepAction, Reason: "idle", Action: attentionAction(f.Attention, f.AttentionDetail)}
	}

	if f.Mode == "bare" {
		return classifyBare(f)
	}
	if f.Mode == "improve" {
		return classifyImprove(f)
	}

	if !f.Done {
		action := "waiting for input"
		if f.Activity != "" {
			action += ": " + f.Activity
		}
		return SweepVerdict{Kind: SweepAction, Reason: "idle", Action: action}
	}

	return classifyDone(f)
}

// classifyBare handles an idle bare (interactive) window. Bare
// windows never get windowstate Done, so with IncludeBare "finished" means
// idle at a turn end after at least one completed turn (TurnCount, written by
// the Stop hook), with no live child sessions. It then goes through classifyDone for the worktree/branch/PR checks.
func classifyBare(f SweepFacts) SweepVerdict {
	if !f.IncludeBare {
		return SweepVerdict{Kind: SweepAction, Reason: "idle", Action: "idle interactive session"}
	}
	switch {
	case f.TurnCount == 0:
		return SweepVerdict{Kind: SweepAction, Reason: "idle", Action: "idle interactive session (no turn completed yet)"}
	case f.LiveChildren > 0:
		return SweepVerdict{Kind: SweepAction, Reason: "idle", Action: fmt.Sprintf("%d live child session(s)", f.LiveChildren)}
	}
	switch {
	case f.LastMsgAsk != "":
		return SweepVerdict{Kind: SweepAction, Reason: "idle", Action: "asked: " + f.LastMsgAsk}
	case f.LastMsgErr != "":
		return SweepVerdict{Kind: SweepAction, Reason: "idle", Action: "could not check last message: " + f.LastMsgErr}
	}
	return classifyDone(f)
}

// attentionAction is the action text for a window whose record raised an
// attention: "asked: <detail>" for a question, else the reason and detail.
func attentionAction(reason, detail string) string {
	label := reason
	switch reason {
	case "question":
		label = "asked"
	case "errors":
		label = "stuck"
	case "message":
		label = "message"
	case "approval":
		label = "missed approval"
	case "timeout":
		label = "timed out"
	}
	if detail == "" {
		return label
	}
	return label + ": " + detail
}

// classifyImprove handles an idle improve window. It has no worktree, branch
// or PR, so once it has completed a turn it is finished and closes; a working
// one never reaches here (ClassifyWindow returns SweepWorking first).
func classifyImprove(f SweepFacts) SweepVerdict {
	if f.TurnCount == 0 {
		return SweepVerdict{Kind: SweepAction, Reason: "idle", Action: "improve session has not started a turn yet"}
	}
	if f.LiveChildren > 0 {
		return SweepVerdict{Kind: SweepAction, Reason: "idle", Action: fmt.Sprintf("%d live child session(s)", f.LiveChildren)}
	}
	return SweepVerdict{Kind: SweepClose, Reason: "improve session finished"}
}

func classifyDone(f SweepFacts) SweepVerdict {
	if f.HasWorktree {
		wt := f.WT
		wt.Window = WindowFacts{Live: true, Status: "idle"} // never self/shell/bare here
		wt.IncludeOpenPRs = true
		v := Classify(wt)
		switch v.Disposition {
		case DispositionEmpty, DispositionLanded:
			return SweepVerdict{Kind: SweepClose, Reason: closeReason(v), Worktree: true, Disposition: v.Disposition}
		case DispositionOpenPR:
			return SweepVerdict{Kind: SweepAction, Reason: "done", Action: reviewPR(f.WTPR)}
		}
		return SweepVerdict{Kind: SweepAction, Reason: "done", Action: v.Reason}
	}

	if f.Branch != "" {
		switch f.BranchPR.State {
		case PROpen:
			return SweepVerdict{Kind: SweepAction, Reason: "done", Action: reviewPR(f.BranchPR)}
		case PRMerged:
			return SweepVerdict{Kind: SweepClose, Reason: "PR merged"}
		case PRClosed:
			return SweepVerdict{Kind: SweepClose, Reason: "PR closed"}
		case PRNone:
			return SweepVerdict{Kind: SweepClose, Reason: "done, no PR"}
		}
		return SweepVerdict{Kind: SweepAction, Reason: "done", Action: "PR lookup failed for " + f.Branch}
	}

	return SweepVerdict{Kind: SweepClose, Reason: "done, no branch"}
}

func closeReason(v Verdict) string {
	if v.Disposition == DispositionEmpty {
		return "no commits"
	}
	return v.Reason
}

func reviewPR(p PRInfo) string {
	if p.Number == 0 {
		return "review PR"
	}
	return fmt.Sprintf("review PR #%d %s", p.Number, p.URL)
}
