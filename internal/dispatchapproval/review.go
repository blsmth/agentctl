package dispatchapproval

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/blsmth/agentctl/internal/config"
)

// ReviewValueFlags are the value-taking dispatch flags a review dispatch
// exempt from the "non-review" approval popup may carry. --prompt and
// --prompt-key are review focus; --model only picks the model. The hook
// (internal/hooks segmentIsReview) and the CLI (ReviewExempt) share them.
// --dir is also allowed, but only with a literal directory (ReviewDirFlag,
// ReviewDirOK), so it is checked on its own rather than listed here.
var ReviewValueFlags = map[string]bool{
	"--review-pr": true, "--agent": true, "-a": true, "--author": true,
	"--prompt": true, "-p": true, "--prompt-key": true, "-k": true,
	"--repo": true, "--timeout": true, "--model": true, "-m": true,
}

// ReviewBoolFlags are the boolean dispatch flags an exempt review dispatch
// may carry.
var ReviewBoolFlags = map[string]bool{"--wait": true}

// ReviewDirFlag is the flag naming the repo an exempt review runs in. Its
// last value must pass ReviewDirOK; the reviewer's own resolution from that
// directory is checked separately (the hook's reviewExemptionTrusted, the
// CLI's reviewerGate).
const ReviewDirFlag = "--dir"

// ReviewDirOK reports whether dir, a --dir value as the dispatch CLI receives
// it, may be part of an exempt review: an absolute path to an existing
// directory (a symlink to one counts). A relative or empty value depends on
// the cwd, and a missing directory is not where a review can run.
func ReviewDirOK(dir string) bool {
	if dir == "" || !filepath.IsAbs(dir) {
		return false
	}
	fi, err := os.Stat(dir)
	return err == nil && fi.IsDir()
}

// ReviewExempt reports whether args, the words after "dispatch" as the CLI
// received them, are a review the dispatch_approval "non-review" mode lets
// through without a popup: the last --review-pr is a positive integer, the
// agent is config.DefaultReviewAgent (no --agent, or a last one naming it),
// every flag is in ReviewValueFlags or ReviewBoolFlags or is --dir, and the
// last --dir, if any, passes ReviewDirOK. It is the hook's segmentIsReview
// applied to the final argv, so the CLI can tell when words the hook never
// saw (appended by xargs, find -exec and the like) took a launch outside the
// exemption.
func ReviewExempt(args []string) bool {
	found, ok := false, false
	agent := config.DefaultReviewAgent
	dir, hasDir := "", false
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
		if !ReviewValueFlags[name] && name != ReviewDirFlag {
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
		case ReviewDirFlag:
			dir, hasDir = value, true
		}
	}
	if hasDir && !ReviewDirOK(dir) {
		return false
	}
	return found && ok && agent == config.DefaultReviewAgent
}
