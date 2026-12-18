package cron

import (
	"strings"
	"time"
)

// Holds reports whether a live scheduled window is still its job's run, so
// it counts toward overlap and max_concurrent. timeout is the job's timeout
// (0 = none). A window stops counting, while staying open for a human, once:
//   - it is Done;
//   - its run ended (RunEnded): it finished a turn, so anything after that is
//     a human's session, not the cron run;
//   - its run died (RunError): a turn ended in an API error (login expired,
//     rate limit, server error); nothing re-prompts an unattended window, so
//     the run is over even if a human later resumes it;
//   - it is past its timeout. The tick sends C-c then; a run still working
//     after that (or resumed by a human) is no longer counted either, so one
//     stuck launch cannot hold a slot for good.
//
// The timeout is judged from the window's own ScheduledAt, which every
// launch rewrites, so a tmux window ID reused after a restart starts fresh.
func Holds(w Window, timeout time.Duration, now time.Time) bool {
	if w.Done || w.RunEnded || w.RunError != "" {
		return false
	}
	return !pastTimeout(w, timeout, now)
}

func pastTimeout(w Window, timeout time.Duration, now time.Time) bool {
	return timeout > 0 && !w.ScheduledAt.IsZero() && now.Sub(w.ScheduledAt) >= timeout
}

// Active lists the windows that hold a scheduled-run slot (Holds), judging
// each against its job's timeout in jobs. A window of a job not in jobs has
// no timeout. The tick's gate, `cron list` and the phone's run list all
// count with it, so they agree.
func Active(ws []Window, jobs []Job, now time.Time) []Window {
	timeouts := make(map[string]time.Duration, len(jobs))
	for _, j := range jobs {
		timeouts[j.Name] = j.TimeoutDuration()
	}
	var out []Window
	for _, w := range ws {
		if Holds(w, timeouts[w.Job], now) {
			out = append(out, w)
		}
	}
	return out
}

// holderList names windows for a skip note: "wodwo-status @1235, es-status
// @1236".
func holderList(ws []Window) string {
	parts := make([]string, 0, len(ws))
	for _, w := range ws {
		parts = append(parts, w.Job+" "+w.ID)
	}
	return strings.Join(parts, ", ")
}
