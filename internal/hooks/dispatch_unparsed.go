package hooks

import (
	"slices"
	"strings"

	"github.com/blsmth/agentctl/internal/logging"
	"mvdan.cc/sh/v3/syntax"
)

// dispatchParsed reports whether the dispatch the gates read
// (gatedDispatchSegment) is a real top-level invocation, so the approval
// popup and the phone can show fields taken from its words. It is false when
// the gate matched dispatch text that only appears inside a script: an
// interpreter's heredoc body (`python3 - <<EOF`), a shell's -c string, eval
// text or a quoted $(...). The gate still fires for those (fail closed); only
// what the human sees changes, since fields scraped from a script body
// (a Python string that mentions --model) would be made up.
//
// The test: the first non-read-only invocation in the command's top-level
// text (topLevelText) must be the gated segment. When the gated segment
// comes from a script body before a real dispatch, the gates read the
// script's words, so the details are unparsed too rather than mixing the two.
// It never panics: a panic reports unparsed.
func dispatchParsed(command string) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			logging.Log("hook-validate-bash: checking for a parsed dispatch panicked: %v", r)
			ok = false
		}
	}()
	gated := gatedDispatchSegment(command)
	if gated == nil {
		return false
	}
	top, parsed := topLevelText(command)
	if !parsed {
		return false
	}
	tokens := rewriteGoRunAgentctl(tokenizeQuoted(strings.TrimSpace(top)))
	for _, inv := range invocationsIn(tokens) {
		if !inv.readOnly() {
			return slices.Equal(inv.seg, gated)
		}
	}
	return false
}

// topLevelText is command with every heredoc body cut, data or executed, and
// no nested command lines appended (unlike invocationText): what is left is
// the shell's own command words, with a -c string, eval text or a quoted
// $(...) still one word. ok is false when the command has a heredoc and does
// not parse, since the bodies cannot be found.
func topLevelText(command string) (string, bool) {
	if !strings.Contains(command, "<<") {
		return command, true
	}
	f, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return "", false
	}
	return cutSpans(command, span{0, uint(len(command))}, heredocBodySpans(f, command)), true
}

// heredocBodySpans returns the byte ranges of the heredoc bodies in f that
// are not inside a command or process substitution. A substitution's body
// is part of the word it sits in (`-p "$(cat <<'EOF' ... EOF)"`, the usual
// way to pass a multi-line prompt), and both views must keep that word
// whole; a quoted one stays a single word either way, so `eval "$(cat
// <<EOF ...)"` is still unparsed.
func heredocBodySpans(f *syntax.File, command string) []span {
	var spans []span
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n.(type) {
		case *syntax.CmdSubst, *syntax.ProcSubst:
			return false
		}
		r, ok := n.(*syntax.Redirect)
		if !ok || (r.Op != syntax.Hdoc && r.Op != syntax.DashHdoc) || r.Hdoc == nil {
			return true
		}
		s, e := r.Hdoc.Pos().Offset(), r.Hdoc.End().Offset()
		if s < e && int(e) <= len(command) {
			spans = append(spans, span{s, e})
		}
		return true
	})
	return spans
}

