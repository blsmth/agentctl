package tmux

import (
	"strings"

	"github.com/blsmth/agentctl/internal/shellquote"
)

// Claude Code walks each agents dir under a hard 3s budget at startup and
// keeps only the files found when it runs out, so under memory pressure an
// agent file that exists can be missing from its list and the launch exits
// with `--agent '<name>' not found`. The launch script retries such a launch
// a bounded number of times (see buildLaunchScript).
const (
	// launchAgentRetries is how many times a not-found launch is retried.
	launchAgentRetries = 2
	// launchAgentRetryPause is the pause before each retry, in seconds.
	launchAgentRetryPause = 3
)

// launchRetry configures the launch script's not-found retry. The zero
// value disables it.
type launchRetry struct {
	// agent is the name passed to claude --agent.
	agent string
	// max is the number of retries.
	max int
	// pause is the wait before each retry, in seconds.
	pause int
}

func (r launchRetry) enabled() bool { return r.agent != "" && r.max > 0 }

// notFound is the fixed string Claude Code prints (on stderr, possibly
// wrapped in colour escapes) when it did not find the agent.
func (r launchRetry) notFound() string {
	return "--agent '" + r.agent + "' not found"
}

// launchRetryFor returns the retry for a launch of shellCmd: enabled only
// for a Claude Code command line (harness.claudeHarness.Command) for
// agentName that is safe to run again as is.
func launchRetryFor(shellCmd, agentName string) launchRetry {
	if agentName == "" || !rerunnable(shellCmd) {
		return launchRetry{}
	}
	prefix := "claude --agent " + shellquote.Quote(agentName)
	if shellCmd != prefix && !strings.HasPrefix(shellCmd, prefix+" ") {
		return launchRetry{}
	}
	return launchRetry{agent: agentName, max: launchAgentRetries, pause: launchAgentRetryPause}
}

// rerunnable reports whether shellCmd can run a second time with the same
// effect: outside single-quoted words (shellquote.Quote's form, including
// its `\'` escape) it has no expansion, redirection or command separator
// other than `||`. A command that reads and then removes a prompt file
// (`"$(cat f)"; rm -f f`, improve) would lose its prompt on a retry;
// RestoreCommand's `resume || fresh` is fine.
func rerunnable(shellCmd string) bool {
	quoted := false
	rs := []rune(shellCmd)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\'':
			quoted = !quoted
		case quoted:
		case c == '\\':
			i++ // an escaped character is literal
		case c == '|' && i+1 < len(rs) && rs[i+1] == '|':
			i++
		case strings.ContainsRune("$`;&|<>\"\n(){}*?[", c):
			return false
		}
	}
	return !quoted
}
