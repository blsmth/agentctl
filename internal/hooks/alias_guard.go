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
	// Every definition needs an =, `ali'a's` and `\alias` hide the word,
	// and bash's alias table is BASH_ALIASES; only a line with none of
	// these skips the parse.
	if !strings.ContainsAny(command, "=\\'\"$`") && !strings.Contains(strings.ToLower(command), "alias") {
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
		switch x := n.(type) {
		case *syntax.CallExpr:
			reason = callAliasReason(x)
		case *syntax.Assign:
			// An assignment (plain, indexed, +=, or a typeset/declare
			// argument) to an alias table defines aliases like `alias`.
			if x.Name != nil && aliasTables[x.Name.Value] {
				reason = aliasReason
			}
		}
		return reason == ""
	})
	if reason != "" || depth >= maxAliasDepth {
		return reason
	}
	for _, line := range append(nestedCommandLines(f, command), heredocBodies(f, command)...) {
		if r := checkAliasTricksDepth(line, depth+1); r != "" {
			return r
		}
	}
	return ""
}

// heredocBodies returns the source of every heredoc body in f. The caller
// passes a line with data-only heredoc bodies already removed
// (stripDataHeredocs), so what is left may be executed: fed to a shell, or
// written to a file the line also runs (`cat > s.sh <<X ... X; . s.sh`).
func heredocBodies(f *syntax.File, command string) []string {
	var out []string
	syntax.Walk(f, func(n syntax.Node) bool {
		r, ok := n.(*syntax.Redirect)
		if !ok || r.Hdoc == nil || (r.Op != syntax.Hdoc && r.Op != syntax.DashHdoc) {
			return true
		}
		s, e := r.Hdoc.Pos().Offset(), r.Hdoc.End().Offset()
		if s < e && int(e) <= len(command) {
			out = append(out, command[s:e])
		}
		return true
	})
	return out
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
//
// The command word is compared after quote removal (wordText), since
// `'alias'`, `\alias` and `ali'a's` all run the builtin. A command word the
// shell expands (`$A x=...`) could be alias too, so any argument that would
// be an opaque definition denies it. A command that writes an alias table
// by name (`set -A aliases ...`, `read -A aliases`, `printf -v
// 'BASH_ALIASES[x]'`) is denied as well.
func callAliasReason(call *syntax.CallExpr) string {
	args := call.Args
	for len(args) > 0 && (cmdWordText(args[0]) == "builtin" || cmdWordText(args[0]) == "command") {
		args = args[1:]
	}
	if len(args) == 0 {
		return ""
	}
	if enablesExpandAliases(args) {
		return expandAliasesReason
	}
	name := cmdWordText(args[0])
	if aliasTableWriters[path.Base(name)] {
		for _, w := range args[1:] {
			if aliasTableWord(wordText(w)) {
				return aliasReason
			}
		}
	}
	if name != "alias" && !wordExpands(args[0]) {
		return ""
	}
	for _, w := range args[1:] {
		// For an expanded command word only a NAME=BODY can define an
		// alias; an option (--timeout=5m, -DFOO=1) alone defines nothing.
		if text := wordText(w); name != "alias" && (!strings.Contains(text, "=") || strings.HasPrefix(text, "-")) {
			continue
		}
		if aliasDefinitionOpaque(w) {
			return aliasReason
		}
	}
	return ""
}

// aliasTables are the shell parameters that hold aliases: zsh's aliases,
// galiases and saliases (and their disabled dis_ forms), bash's
// BASH_ALIASES. Assigning to them defines aliases without `alias`.
var aliasTables = map[string]bool{
	"aliases": true, "galiases": true, "saliases": true,
	"dis_aliases": true, "dis_galiases": true, "dis_saliases": true,
	"BASH_ALIASES": true,
}

// aliasTableWriters are builtins that can assign to a parameter named in
// their arguments.
var aliasTableWriters = map[string]bool{
	"set": true, "read": true, "printf": true, "mapfile": true, "readarray": true,
	"getopts": true, "zparseopts": true, "vared": true, "typeset": true, "declare": true,
	"local": true, "export": true, "readonly": true,
}

// aliasTableWord reports whether an argument names an alias table, bare,
// indexed (`aliases[x]`) or as an option value (`-vBASH_ALIASES[x]`).
func aliasTableWord(text string) bool {
	text = strings.TrimLeft(text, "-+")
	for name := range aliasTables {
		for _, form := range []string{text, strings.TrimPrefix(text, "v"), strings.TrimPrefix(text, "A")} {
			if form == name || strings.HasPrefix(form, name+"[") || strings.HasPrefix(form, name+"=") || strings.HasPrefix(form, name+"+=") {
				return true
			}
		}
	}
	return false
}

// wordExpands reports whether the shell builds w by expansion (a parameter,
// command or arithmetic substitution), so its final text is unknown.
func wordExpands(w *syntax.Word) bool {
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
	return false
}

// enablesExpandAliases reports whether a simple command turns alias
// expansion on: `shopt -s ... expand_aliases`, or a shell started with
// `-O expand_aliases`.
func enablesExpandAliases(args []*syntax.Word) bool {
	name := path.Base(cmdWordText(args[0]))
	set := false
	for i, w := range args {
		text := cmdWordText(w)
		if text != "expand_aliases" {
			if name == "shopt" && strings.HasPrefix(text, "-") && strings.Contains(text, "s") {
				set = true
			}
			continue
		}
		if name == "shopt" && set {
			return true
		}
		if i > 0 && cmdWordText(args[i-1]) == "-O" {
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
	if wordExpands(w) {
		return true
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

// cmdWordText is wordText with the backslash escapes of unquoted parts
// removed, as the shell sees a command word: `\alias` is alias.
func cmdWordText(w *syntax.Word) string {
	var b strings.Builder
	for _, p := range w.Parts {
		lit, ok := p.(*syntax.Lit)
		if !ok {
			b.WriteString(wordText(&syntax.Word{Parts: []syntax.WordPart{p}}))
			continue
		}
		v := lit.Value
		for i := 0; i < len(v); i++ {
			if v[i] == '\\' && i+1 < len(v) {
				i++
			}
			b.WriteByte(v[i])
		}
	}
	return b.String()
}
