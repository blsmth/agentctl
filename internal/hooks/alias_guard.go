package hooks

import (
	"path"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// The approval gates find gated agentctl commands by scanning the words of a
// command line, and a shell alias hides them: with alias expansion on,
// `alias x='agentctl dispatch ...'` followed by `x` on a later line runs a
// dispatch whose words no scan sees as one, and the shell (not the gate)
// appends whatever follows `x`. So a line that defines an alias the gates
// cannot see through, or turns alias expansion on, is denied, as the gates
// deny other constructs they cannot show faithfully. Harmless aliases (a
// plain body that names no agentctl, shell, wrapper or alias machinery, such
// as `alias ll='ls -la'`) still pass.

// aliasReason is the deny reason for a line that defines an alias the
// approval gates cannot see through.
const aliasReason = "\U0001F6D1 BLOCKED: this defines a shell alias that could run agentctl (or a shell, wrapper or expansion) " +
	"out of sight of the approval check. Run agentctl directly, with its full command line, instead of through an alias."

// expandAliasesReason is the deny reason for turning alias expansion on.
const expandAliasesReason = "\U0001F6D1 BLOCKED: this turns on shell alias expansion (expand_aliases), which lets an alias run " +
	"agentctl out of sight of the approval check. Run commands directly instead of through aliases."

// maxAliasDepth caps how deeply nested command lines (bash -c, eval, "$(...)")
// are rescanned for alias definitions.
const maxAliasDepth = 4

// aliasBodyWords are words that make an alias body opaque to the gates: the
// agentctl binary, shells and interpreters of command lines, exec wrappers
// that run their arguments, and the alias and go run machinery. agentctl's
// subcommand names are listed too, for zsh global aliases.
var aliasBodyWords = map[string]bool{
	"eval": true, "source": true, ".": true, "exec": true, "command": true, "builtin": true,
	"xargs": true, "parallel": true, "find": true, "env": true, "sudo": true, "doas": true,
	"timeout": true, "nice": true, "nohup": true, "setsid": true, "time": true, "stdbuf": true,
	"go": true, "alias": true, "shopt": true, "setopt": true,
	"dispatch": true, "cron": true, "template": true, "agents": true, "agent-manager": true,
}

// checkAliasTricks reports a deny reason when command defines an alias the
// approval gates cannot see through or turns alias expansion on. Nested
// command lines (a shell's -c argument, eval, a quoted "$(...)") are checked
// too. A line that does not parse is checked by its text: it is denied when
// it mentions expand_aliases, or an alias definition and agentctl.
func checkAliasTricks(command string) string {
	return checkAliasTricksDepth(command, 0)
}

func checkAliasTricksDepth(command string, depth int) string {
	if !strings.Contains(command, "alias") {
		return ""
	}
	f, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return aliasTextReason(command)
	}
	reason := ""
	syntax.Walk(f, func(n syntax.Node) bool {
		if reason != "" {
			return false
		}
		if call, ok := n.(*syntax.CallExpr); ok {
			reason = callAliasReason(call)
		}
		return reason == ""
	})
	if reason != "" || depth >= maxAliasDepth {
		return reason
	}
	for _, line := range nestedCommandLines(f, command) {
		if r := checkAliasTricksDepth(line, depth+1); r != "" {
			return r
		}
	}
	return ""
}

// aliasTextReason is checkAliasTricks for a line the parser rejects.
func aliasTextReason(command string) string {
	if strings.Contains(command, "expand_aliases") {
		return expandAliasesReason
	}
	if strings.Contains(command, "agentctl") {
		for _, t := range tokenizeQuoted(command) {
			if t.text == "alias" && !t.quoted {
				return aliasReason
			}
		}
	}
	return ""
}

// callAliasReason checks one simple command: `alias` (behind builtin or
// command) with an opaque definition, or a shell option that enables alias
// expansion.
func callAliasReason(call *syntax.CallExpr) string {
	args := call.Args
	for len(args) > 0 && (args[0].Lit() == "builtin" || args[0].Lit() == "command") {
		args = args[1:]
	}
	if len(args) == 0 {
		return ""
	}
	if enablesExpandAliases(args) {
		return expandAliasesReason
	}
	if args[0].Lit() != "alias" {
		return ""
	}
	for _, w := range args[1:] {
		if aliasDefinitionOpaque(w) {
			return aliasReason
		}
	}
	return ""
}

// enablesExpandAliases reports whether a simple command turns alias
// expansion on: `shopt -s ... expand_aliases`, or a shell started with
// `-O expand_aliases`.
func enablesExpandAliases(args []*syntax.Word) bool {
	name := path.Base(wordText(args[0]))
	set := false
	for i, w := range args {
		text := wordText(w)
		if text != "expand_aliases" {
			if name == "shopt" && strings.HasPrefix(text, "-") && strings.Contains(text, "s") {
				set = true
			}
			continue
		}
		if name == "shopt" && set {
			return true
		}
		if i > 0 && wordText(args[i-1]) == "-O" {
			return true
		}
	}
	return false
}

// aliasDefinitionOpaque reports whether one argument of `alias` defines an
// alias the gates cannot see through. An option (`-g`, a zsh global alias,
// which expands anywhere on a line) counts; `-p` (print) does not. A
// NAME=BODY whose body the shell builds by expansion, or that would expand
// or requote when the alias runs (any $, backtick, backslash, quote or
// glob/brace character), or that names agentctl or a word in
// aliasBodyWords (or a shell), counts. A bare NAME (print it) does not.
func aliasDefinitionOpaque(w *syntax.Word) bool {
	for _, p := range w.Parts {
		switch q := p.(type) {
		case *syntax.Lit, *syntax.SglQuoted:
		case *syntax.DblQuoted:
			for _, dp := range q.Parts {
				if _, ok := dp.(*syntax.Lit); !ok {
					return true
				}
			}
		default:
			return true
		}
	}
	text := wordText(w)
	if strings.HasPrefix(text, "-") {
		return text != "-p" && text != "--"
	}
	eq := strings.IndexByte(text, '=')
	if eq < 0 {
		return false
	}
	return aliasBodyOpaque(text[eq+1:])
}

// aliasBodyOpaque reports whether an alias body (after the definition's own
// quote removal) is not a plain command the gates can ignore.
func aliasBodyOpaque(body string) bool {
	if strings.Contains(body, "agentctl") || strings.ContainsAny(body, "$`\\'\"*?[{(<>") {
		return true
	}
	for _, word := range strings.FieldsFunc(body, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == ';' || r == '&' || r == '|'
	}) {
		base := path.Base(word)
		if aliasBodyWords[base] || shellNames[base] {
			return true
		}
	}
	return false
}
