package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/sessionlog"
	"github.com/blsmth/agentctl/internal/sessions"
)

// StatusLogOptions are the `status log` flags.
type StatusLogOptions struct {
	Last   int
	Since  string
	Errors bool
	Full   bool
	JSON   bool
}

// logEventJSON is the --json shape of one event.
type logEventJSON struct {
	TS        string `json:"ts"`
	Kind      string `json:"kind"`
	Tool      string `json:"tool,omitempty"`
	Summary   string `json:"summary"`
	Text      string `json:"text,omitempty"`
	IsError   bool   `json:"is_error"`
	ToolUseID string `json:"tool_use_id,omitempty"`
}

// errNoTranscript marks a target whose transcript is missing; what is known
// about the window has already been printed.
var errNoTranscript = errors.New("no transcript")

// RunStatusLog prints a plain-text timeline of what a session did, from its
// own transcript (never the newest log in the project dir).
func RunStatusLog(ref string, opts StatusLogOptions) error {
	if host, _, ok := parseHostRef(ref); ok {
		return fmt.Errorf("remote transcripts aren't available yet (host %s)", host)
	}
	tgt, err := loadTarget(ref)
	if err != nil {
		return err
	}
	return runStatusLog(os.Stdout, tgt, opts, time.Local, time.Now())
}

// logTarget returns the header facts and transcript path of a resolved target.
func logTarget(tgt statusTarget) (head, path, sessionID string, live bool) {
	if c := tgt.closed; c != nil {
		agent := ""
		state := "closed"
		if c.Closed != nil {
			agent = firstNonEmpty(c.Closed.Instance, c.Closed.Agent)
			path = c.Closed.LogPath // fallback: the ID lookup wins below
			state = "closed (" + closedState(*c.Closed) + ")"
		}
		return fmt.Sprintf("%s  %s  agent=%s  state=%s", dashIfEmpty(c.Handle), dashIfEmpty(c.Label), dashIfEmpty(agent), state), path, c.SessionID, false
	}
	sr := tgt.row
	return fmt.Sprintf("%s  %s  agent=%s  state=%s", dashIfEmpty(sr.handle), dashIfEmpty(firstNonEmpty(sr.label, sr.row.Name)), dashIfEmpty(sr.row.Name), dashIfEmpty(sr.row.State)),
		sr.meta.LogPath, sr.row.SessionID, true
}

func runStatusLog(out io.Writer, tgt statusTarget, opts StatusLogOptions, loc *time.Location, now time.Time) error {
	ro := sessionlog.Options{Last: opts.Last, Now: now}
	if ro.Last == 0 {
		ro.Last = 40
	}
	if opts.Last < 0 {
		return fmt.Errorf("--last must be positive")
	}
	if opts.Since != "" {
		d, err := sessions.ParseSince(opts.Since)
		if err != nil {
			return err
		}
		ro.Since = d
	}
	ro.ErrorsOnly = opts.Errors

	head, path, sid, live := logTarget(tgt)
	ro.MarkRunning = live
	// A live window's recorded path first, else the file named by the session
	// ID (always the case for a closed one). Never "the newest log in the
	// project dir".
	if !live && sid != "" {
		if p := sessions.FindLogBySessionID(sid); p != "" {
			path = p
		}
	}
	if path != "" {
		if _, err := os.Stat(path); err != nil {
			path = ""
		}
	}
	if path == "" && sid != "" {
		path = sessions.FindLogBySessionID(sid)
	}
	if path == "" {
		if !opts.JSON {
			fmt.Fprintln(out, head)
			fmt.Fprintf(out, "log: -  (session id %s)\n", dashIfEmpty(sid))
		}
		return fmt.Errorf("%w yet: the window has no session transcript (launch pending or failed); see `agentctl status %s`", errNoTranscript, firstNonEmpty(sid, "list"))
	}

	evs, err := sessionlog.Read(path, ro)
	if err != nil {
		return err
	}

	if opts.JSON {
		js := make([]logEventJSON, 0, len(evs))
		for _, e := range evs {
			j := logEventJSON{TS: e.TS.UTC().Format(time.RFC3339), Kind: e.Kind, Tool: e.Tool, Summary: eventSummary(e), IsError: e.IsError, ToolUseID: e.ToolUseID}
			if opts.Full {
				j.Text = e.Text
			}
			js = append(js, j)
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(js)
	}

	fmt.Fprintln(out, head)
	fmt.Fprintf(out, "log: %s\n", path)
	if len(evs) == 0 {
		fmt.Fprintln(out, "(no events)")
		return nil
	}
	today := now.In(loc).Format("2006-01-02")
	lastDay := today
	for _, e := range evs {
		ts := "--:--:--"
		if !e.TS.IsZero() {
			lt := e.TS.In(loc)
			ts = lt.Format("15:04:05")
			// A day separator before the first event that is not from today,
			// and again whenever the day changes.
			if day := lt.Format("2006-01-02"); day != lastDay {
				fmt.Fprintf(out, "--- %s ---\n", lt.Format("Mon 01-02"))
				lastDay = day
			}
		}
		sum := eventSummary(e)
		var rest []string
		switch {
		case opts.Full && e.Text != "" && (e.Kind == sessionlog.KindText || e.Kind == sessionlog.KindUser || e.Kind == sessionlog.KindMsg):
			first, more, _ := strings.Cut(e.Text, "\n")
			sum = first
			if e.Kind == sessionlog.KindMsg {
				sum = "from " + e.From + ": " + first
			}
			rest = strings.Split(more, "\n")
		case opts.Full && e.Text != "" && e.Kind == sessionlog.KindTool && !e.IsError:
			rest = strings.Split(e.Text, "\n") // an error's output shows under its error line
		case opts.Full && e.Kind == sessionlog.KindError && e.Text != "":
			if _, more, _ := strings.Cut(e.Text, "\n"); strings.TrimSpace(more) != "" {
				rest = strings.Split(more, "\n")
			}
		}
		fmt.Fprintf(out, "%s  %-5s  %s\n", ts, e.Kind, sum)
		for _, l := range rest {
			fmt.Fprintf(out, "%s\n", strings.TrimRight("          "+l, " \t"))
		}
	}
	return nil
}

func eventSummary(e sessionlog.Event) string {
	if e.Running {
		return e.Summary + "  (running)"
	}
	return e.Summary
}

