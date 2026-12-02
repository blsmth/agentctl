package cmd

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/blsmth/agentctl/internal/attention"
	"github.com/blsmth/agentctl/internal/backendauth"
	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/hooks"
	"github.com/blsmth/agentctl/internal/llm"
	"github.com/blsmth/agentctl/internal/textutil"
)

const (
	// lastMsgTimeout bounds one LLM check.
	lastMsgTimeout = 10 * time.Second
	// lastMsgConcurrency caps the concurrent LLM checks.
	lastMsgConcurrency = 4
	// lastMsgTailRunes is how much of the last message the LLM sees.
	lastMsgTailRunes = 2000
	// lastMsgSummaryRunes caps a summary taken from the LLM's reply.
	lastMsgSummaryRunes = 80
)

// lastMsgCheck is the verdict on a bare close candidate's final message. Ask
// is what it asks the human; Err is why it could not be checked. Both empty
// means the window may close.
type lastMsgCheck struct {
	Ask string
	Err string
}

// lastMsgDeps are the seams of the last-message check.
type lastMsgDeps struct {
	// Text returns the window's last assistant text ("" when it has none, e.g.
	// a tool_use turn) or an error when the transcript cannot be read.
	Text func(logPath string) (string, error)
	// LLM is nil when no completer is configured: the heuristic decides alone.
	LLM llm.Completer
}

// readLastText reads the last assistant text of the transcript at path through
// hooks.LastAssistantText (the helper the Stop hook uses). A file that exists
// but cannot be read yields "" there and so counts as a turn with no text.
func readLastText(path string) (string, error) {
	if path == "" {
		return "", errors.New("no transcript recorded")
	}
	if _, err := os.Stat(path); err != nil {
		return "", errors.New("transcript unreadable")
	}
	return hooks.LastAssistantText(path), nil
}

// checkLastMessage decides whether a bare window's final message waits on the
// human. It fails safe: anything it cannot determine keeps the window open.
func checkLastMessage(ctx context.Context, d lastMsgDeps, logPath string) lastMsgCheck {
	text, err := d.Text(logPath)
	if err != nil {
		return lastMsgCheck{Err: err.Error()}
	}
	if strings.TrimSpace(text) == "" {
		return lastMsgCheck{} // a tool_use turn: no question to ask
	}
	if detail, ok := attention.Question(text); ok {
		return lastMsgCheck{Ask: detail}
	}
	if d.LLM == nil {
		return lastMsgCheck{}
	}
	ctx, cancel := context.WithTimeout(ctx, lastMsgTimeout)
	defer cancel()
	out, err := d.LLM.Complete(ctx, lastMsgPrompt(text))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return lastMsgCheck{Err: "LLM timed out"}
		}
		return lastMsgCheck{Err: textutil.Truncate("LLM error: "+textutil.OneLine(err.Error()), 60, "…")}
	}
	ask, summary, ok := parseLastMsgReply(out)
	switch {
	case !ok:
		return lastMsgCheck{Err: "unclear LLM reply"}
	case ask:
		return lastMsgCheck{Ask: summary}
	}
	return lastMsgCheck{}
}

// lastMsgPrompt is the tiny classification prompt over the message's tail.
func lastMsgPrompt(text string) string {
	r := []rune(strings.TrimSpace(text))
	if len(r) > lastMsgTailRunes {
		r = r[len(r)-lastMsgTailRunes:]
	}
	return "Below is the final message of a coding agent's turn. Does it ask the human a question, " +
		"request a decision or approval, or wait for their input? " +
		"Reply on one line: YES or NO, then \" | \" and a summary of the ask in at most 12 words (for NO, any short summary).\n\n" +
		"<message>\n" + string(r) + "\n</message>"
}

// parseLastMsgReply reads "YES | summary" / "NO"; ok is false for anything else.
func parseLastMsgReply(out string) (ask bool, summary string, ok bool) {
	line := strings.TrimSpace(out)
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	line = strings.TrimLeft(line, "*`\"' ")
	head, rest, _ := strings.Cut(line, "|")
	if rest == "" {
		fields := strings.Fields(head)
		if len(fields) > 1 {
			head, rest = fields[0], strings.Join(fields[1:], " ")
		}
	}
	switch strings.ToUpper(strings.Trim(strings.TrimSpace(head), "*`\".,:-")) {
	case "YES":
		summary = textutil.Truncate(textutil.OneLine(strings.Trim(strings.TrimSpace(rest), "*`\"")), lastMsgSummaryRunes, "…")
		if summary == "" {
			summary = "asks for your input"
		}
		return true, summary, true
	case "NO":
		return false, "", true
	}
	return false, "", false
}

// checkLastMessages runs checkLastMessage for each log path with at most
// lastMsgConcurrency in flight, keyed by window ID.
func checkLastMessages(ctx context.Context, d lastMsgDeps, logPaths map[string]string) map[string]lastMsgCheck {
	out := make(map[string]lastMsgCheck, len(logPaths))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, lastMsgConcurrency)
	for id, p := range logPaths {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			c := checkLastMessage(ctx, d, p)
			mu.Lock()
			out[id] = c
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// sweepCompleter returns the completer sweep asks (the one short titles use),
// or nil when none is configured: titles off, no backend, or no key.
func sweepCompleter() llm.Completer {
	s := config.Load().EffectiveTitles()
	if !s.Enabled || backendauth.Available(s.BackendName, s.Backend) != nil {
		return nil
	}
	c, err := llm.NewNousClient(s.BackendName, s.Backend, s.Model)
	if err != nil {
		return nil
	}
	return c
}

// heuristicOnlyNote is the human-output footer when no LLM was available.
const heuristicOnlyNote = "No LLM configured: bare windows were checked for a question by heuristic only."
