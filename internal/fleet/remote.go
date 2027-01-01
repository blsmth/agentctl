package fleet

import (
	"strconv"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/state"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// RowFromWindow is the inverse of ToWindow for the fields a row renders:
// state, done, activity, recap, PR, branch, context, label and so on. It is
// best effort (a Window carries no token counts, log path or windowstate
// record) and exists for rows that come from another machine's serve, where
// the Window is all there is. The row keeps the Window in Remote, and its
// Label is pinned to the host's label (Label returns it as is).
func RowFromWindow(w Window) Row {
	r := Row{
		Session:  w.Session,
		Project:  w.Project,
		Detached: w.Detached,
		Parent:   w.Parent,
		PRNumber: w.PRNumber,
		PRURL:    w.PRURL,
		Host:     w.Host,
		AgentState: state.AgentState{
			Name:           w.Agent,
			WindowID:       w.WindowID,
			Nick:           w.Nick,
			WindowIndex:    w.WindowIndex,
			State:          w.State,
			Done:           w.Done,
			TurnDone:       w.TurnDone,
			ContextPct:     w.ContextPct,
			WorktreePath:   w.WorktreePath,
			Ticket:         w.Issue,
			ModelName:      w.Model,
			Harness:        w.Harness,
			Account:        w.Account,
			Backend:        w.Backend,
			Mode:           w.Mode,
			TicketRef:      w.Ticket,
			Branch:         w.Branch,
			PRNumber:       w.PRNumber,
			PRURL:          w.PRURL,
			LastToolDetail: w.Activity,
			ScheduledBy:    w.ScheduledBy,
			APIError:       w.LastError,
		},
	}
	r.Dispatched = w.Parent != "" || w.Detached || w.Mode != ""
	if w.Label != "" {
		r.ShortTitle, r.ShortManual = w.Label, true
	}
	if w.Recap != "" {
		r.Recap = RecapLine{Text: w.Recap, Source: parseRecapSource(w.RecapSource), Title: w.Title, Role: w.Role}
	}
	if w.Attention != "" {
		r.Attention = &windowstate.Attention{Reason: w.Attention, Detail: w.AttentionDetail}
	}
	if w.State == "blocked" {
		r.PendingTool, r.PendingToolDetail = w.PendingTool, w.PendingToolDetail
	}
	if t, err := time.Parse(time.RFC3339, w.StateSince); err == nil {
		// The host's last state change is the best activity time a Window
		// carries (the row's age column).
		r.StateSince, r.LastActivity = t, t.Unix()
	}
	if t, err := time.Parse(time.RFC3339, w.ScheduledAt); err == nil {
		r.ScheduledAt = t
	}
	if r.Ticket == 0 {
		// Ticket is "#42" or "owner/repo#42" in windowstate form.
		if _, n, ok := strings.Cut(w.Ticket, "#"); ok {
			r.Ticket, _ = strconv.Atoi(n)
		}
	}
	win := w
	r.Remote = &win
	return r
}

// parseRecapSource is the inverse of RecapSource.String.
func parseRecapSource(s string) RecapSource {
	switch s {
	case "summary":
		return RecapSummary
	case "task":
		return RecapTask
	case "title":
		return RecapTitle
	case "activity":
		return RecapActivity
	}
	return RecapNone
}

// ParseRollup is the inverse of RollupStatus.String; an unknown name reads
// as idle.
func ParseRollup(s string) RollupStatus {
	switch s {
	case "blocked":
		return RollupBlocked
	case "working":
		return RollupWorking
	case "done":
		return RollupDone
	}
	return RollupIdle
}
