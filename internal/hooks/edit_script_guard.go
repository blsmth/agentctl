package hooks

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Agents are told to change files with the Edit and Write tools, but keep
// doing it with a Bash script: `cat >> f <<'EOF'`, `tee -a f <<'EOF'`,
// `python3 - <<'EOF' ... open(p, 'w') ...` and `perl -pi`. The deny message
// of every other guard says nothing about what to do instead, so the agent
// re-runs the change as a Written script file. This guard denies the inline
// forms on a path inside a git repository or worktree, with a message that
// names the tools to use. Appends to files outside any repo (notes, agent
// memory, /tmp) and read-only analysis scripts pass. A script file written
// and run in the same call is out of scope; the message covers it.

// editScriptReason is the deny reason; %s is the path being edited.
const editScriptReason = "\U0001F6D1 BLOCKED: this edits %s with a shell script. Use the Edit tool (or Write for a new file) for %s; " +
	"do not re-run this as a script file."

// maxEditScriptDepth caps how deeply nested command lines (bash -c, eval,
// "$(...)") are rescanned.
const maxEditScriptDepth = 4

var (
	pythonCmdRe = regexp.MustCompile(`^python[0-9.]*$`)
	// pyWriteRe matches a file write in a python body: open() in a write or
	// append mode, write_text, write_bytes, or a .write( call.
	pyWriteRe = regexp.MustCompile(`open\([^)]*['"][wax]\+?b?t?['"]|\.write_text\(|\.write_bytes\(|\.write\(`)
	// pyLiteralRe matches a string literal that could be a path.
	pyLiteralRe = regexp.MustCompile(`["']([^"'\s()=,]*[/.][^"'\s()=,]*)["']`)
)

// checkEditScript reports a deny reason when command edits a file inside a
// git repo with an inline shell script. cwd is the Bash tool's directory
// ("" is unknown, which leaves relative paths unchecked).
func checkEditScript(command, cwd string) string {
	if !strings.Contains(command, "<<") && !strings.Contains(command, "perl") {
		return ""
	}
	return editScriptDepth(command, cwd, 0)
}

func editScriptDepth(command, cwd string, depth int) string {
	f, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return ""
	}
	reason := ""
	syntax.Walk(f, func(n syntax.Node) bool {
		if reason != "" {
			return false
		}
		st, ok := n.(*syntax.Stmt)
		if !ok {
			return true
		}
		call, ok := st.Cmd.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		if cmdWordText(call.Args[0]) == "cd" {
			cwd = scriptCdTarget(call.Args[1:], cwd)
			return true
		}
		reason = editScriptCall(st, call, command, cwd)
		return true
	})
	if reason != "" || depth >= maxEditScriptDepth {
		return reason
	}
	for _, line := range nestedCommandLines(f, command) {
		if r := editScriptDepth(line, cwd, depth+1); r != "" {
			return r
		}
	}
	return ""
}

// scriptCdTarget returns the directory after `cd args` from cwd, "" when unknown.
func scriptCdTarget(args []*syntax.Word, cwd string) string {
	if len(args) != 1 {
		return ""
	}
	return resolveScriptPath(wordText(args[0]), cwd)
}

func editScriptCall(st *syntax.Stmt, call *syntax.CallExpr, command, cwd string) string {
	name := path.Base(cmdWordText(call.Args[0]))
	args := call.Args[1:]
	var heredoc *syntax.Redirect
	for _, r := range st.Redirs {
		if (r.Op == syntax.Hdoc || r.Op == syntax.DashHdoc) && r.Hdoc != nil {
			heredoc = r
		}
	}
	switch {
	case name == "perl":
		return perlEditReason(args, cwd)
	case heredoc == nil:
		return ""
	case name == "cat":
		for _, r := range st.Redirs {
			if (r.Op == syntax.AppOut || r.Op == syntax.RdrOut || r.Op == syntax.RdrClob) && r.Word != nil {
				if p := repoPath(wordText(r.Word), cwd); p != "" {
					return reasonFor(p)
				}
			}
		}
	case name == "tee":
		for _, w := range args {
			if t := wordText(w); !strings.HasPrefix(t, "-") {
				if p := repoPath(t, cwd); p != "" {
					return reasonFor(p)
				}
			}
		}
	case pythonCmdRe.MatchString(name):
		return pythonEditReason(args, heredoc, command, cwd)
	}
	return ""
}

func reasonFor(p string) string {
	return strings.ReplaceAll(editScriptReason, "%s", p)
}

// pythonEditReason checks `python3 [opts] - [args] <<EOF`: the body writes a
// file and names a path inside a repo, literally or as an argument.
func pythonEditReason(args []*syntax.Word, heredoc *syntax.Redirect, command, cwd string) string {
	var argv []string
	for i, w := range args {
		t := wordText(w)
		switch {
		case t == "-c" || t == "-m":
			return ""
		case t == "-":
			for _, a := range args[i+1:] {
				argv = append(argv, wordText(a))
			}
			return pythonBodyReason(argv, heredoc, command, cwd)
		case !strings.HasPrefix(t, "-"):
			return "" // a script file, not stdin
		}
	}
	return pythonBodyReason(nil, heredoc, command, cwd)
}

func pythonBodyReason(argv []string, heredoc *syntax.Redirect, command, cwd string) string {
	s, e := heredoc.Hdoc.Pos().Offset(), heredoc.Hdoc.End().Offset()
	if s >= e || int(e) > len(command) {
		return ""
	}
	body := command[s:e]
	if !pyWriteRe.MatchString(body) {
		return ""
	}
	for _, a := range argv {
		if p := repoPath(a, cwd); p != "" && !strings.HasPrefix(a, "-") {
			return reasonFor(p)
		}
	}
	for _, m := range pyLiteralRe.FindAllStringSubmatch(body, -1) {
		if p := repoPath(m[1], cwd); p != "" {
			return reasonFor(p)
		}
	}
	return ""
}

// perlEditReason checks `perl -pi ...` and `perl -i ...` on an existing file
// inside a repo.
func perlEditReason(args []*syntax.Word, cwd string) string {
	inPlace := false
	for _, w := range args {
		t := wordText(w)
		if strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "--") && strings.Contains(strings.SplitN(t, "e", 2)[0], "i") {
			inPlace = true
		}
	}
	if !inPlace {
		return ""
	}
	for _, w := range args {
		t := wordText(w)
		if strings.HasPrefix(t, "-") {
			continue
		}
		if p := repoPath(t, cwd); p != "" {
			if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
				return reasonFor(p)
			}
		}
	}
	return ""
}

// resolveScriptPath makes text absolute: ~ and $HOME expand, a relative path
// joins cwd. "" means unknown (other expansions, or a relative path with no
// cwd).
func resolveScriptPath(text, cwd string) string {
	switch {
	case text == "~" || strings.HasPrefix(text, "~/"):
		home, _ := os.UserHomeDir()
		if home == "" {
			return ""
		}
		text = filepath.Join(home, strings.TrimPrefix(text, "~"))
	case strings.HasPrefix(text, "$HOME/") || strings.HasPrefix(text, "${HOME}/"):
		home, _ := os.UserHomeDir()
		if home == "" {
			return ""
		}
		text = filepath.Join(home, text[strings.IndexByte(text, '/'):])
	}
	if text == "" || strings.ContainsAny(text, "$`*?[{") {
		return ""
	}
	if !filepath.IsAbs(text) {
		if cwd == "" {
			return ""
		}
		text = filepath.Join(cwd, text)
	}
	return filepath.Clean(text)
}

// repoPath returns the absolute path for text when it lies inside a git
// repository or worktree (an ancestor holds .git), else "".
func repoPath(text, cwd string) string {
	p := resolveScriptPath(text, cwd)
	if p == "" || !inGitRepo(p) {
		return ""
	}
	return p
}

// inGitRepo reports whether p, or the nearest ancestor that exists, has a
// .git entry in it or above it. Symlinks are resolved first.
func inGitRepo(p string) bool {
	dir := p
	for {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			dir = resolved
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}
