package dispatchapproval

import (
	"strconv"
	"strings"

	"github.com/blsmth/agentctl/internal/config"
)

// ReviewValueFlags are the value-taking dispatch flags a review dispatch
// exempt from the "non-review" approval popup may carry. --prompt and
// --prompt-key are review focus; --model only picks the model. The hook
// (internal/hooks segmentIsReview) and the CLI (ReviewExempt) share them.
var ReviewValueFlags = map[string]bool{
	"--review-pr": true, "--agent": true, "-a": true, "--author": true,
	"--prompt": true, "-p": true, "--prompt-key": true, "-k": true,
	"--repo": true, "--timeout": true, "--model": true, "-m": true,
}

// ReviewBoolFlags are the boolean dispatch flags an exempt review dispatch
// may carry.
var ReviewBoolFlags = map[string]bool{"--wait": true}

// ReviewExempt reports whether args, the words after "dispatch" as the CLI
// received them, are a review the dispatch_approval "non-review" mode lets
// through without a popup: the last --review-pr is a positive integer, the
// agent is config.DefaultReviewAgent (no --agent, or a last one naming it),
// and every flag is in ReviewValueFlags or ReviewBoolFlags. It is the hook's
// segmentIsReview applied to the final argv, so the CLI can tell when words
// the hook never saw (appended by xargs, find -exec and the like) took a
// launch outside the exemption.
func ReviewExempt(args []string) bool {
	found, ok := false, false
	agent := config.DefaultReviewAgent
	for i := 0; i < len(args); i++ {
		name, inline, hasInline := args[i], "", false
		if strings.HasPrefix(name, "--") {
			if eq := strings.IndexByte(name, '='); eq > 0 {
				name, inline, hasInline = name[:eq], name[eq+1:], true
			}
		}
		if ReviewBoolFlags[name] && !hasInline {
			continue
		}
		if !ReviewValueFlags[name] {
			return false
		}
		value := inline
		if !hasInline {
			if i+1 >= len(args) {
				return false
			}
			i++
			value = args[i]
		}
		switch name {
		case "--review-pr":
			n, err := strconv.Atoi(value)
			found, ok = true, err == nil && n > 0
		case "--agent", "-a":
			agent = value
		}
	}
	return found && ok && agent == config.DefaultReviewAgent
}
