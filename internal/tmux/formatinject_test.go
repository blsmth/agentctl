package tmux

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// formatPayload is a tmux #() job: if tmux format-expands it, it runs.
const formatPayload = "#(touch x)"

// TestFormatArgBuildersEscapePayload feeds a #() payload to each builder
// whose output tmux format-expands and checks it comes out escaped.
func TestFormatArgBuildersEscapePayload(t *testing.T) {
	const escaped = "##(touch x)"
	flagValue := func(args []string, flag string) string {
		i := slices.Index(args, flag)
		if i < 0 || i+1 >= len(args) {
			return ""
		}
		return args[i+1]
	}
	tests := []struct {
		name string
		got  string
	}{
		{"new-session -c", flagValue(newSessionArgs("/w/"+formatPayload, ""), "-c")},
		{"new-window -c (shell window)", flagValue(newShellWindowArgs("s", "/w/"+formatPayload), "-c")},
		{"set-titles-string", titleString(formatPayload)},
		{"hub close run-shell", hubCloseShell([][]string{{"detach-client", "-t", formatPayload}})},
		{"remote mirror new-window -n", flagValue(remoteMirrorNewWindowArgs(formatPayload, "true"), "-n")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(tt.got, escaped) {
				t.Errorf("got %q, want it to contain %q", tt.got, escaped)
			}
			// No '#(' that is not part of a '##' pair.
			if strings.Contains(strings.ReplaceAll(tt.got, "##", ""), "#(") {
				t.Errorf("got %q: unescaped #(", tt.got)
			}
		})
	}
	if got, want := titleString("p"), "agentctl · p · #W"; got != want {
		t.Errorf("titleString(p) = %q, want %q (#W must still expand)", got, want)
	}
}

// formatExpandedFlags maps a flag to the tmux commands that format-expand its
// value (tmux 3.6a): -c is the cwd of a spawn, -n a new window's name, -d a
// popup's cwd, -T a popup or menu title. The same letters mean something else
// elsewhere (-c is a client for display-message and switch-client, -T a key
// table for list-keys), so the rule applies only in a function that names
// one of these commands.
var formatExpandedFlags = map[string][]string{
	"-c": {"new-session", "new-window", "split-window", "respawn-pane", "respawn-window"},
	"-n": {"new-session", "new-window"},
	"-d": {"display-popup"},
	"-T": {"display-popup", "display-menu"},
}

// formatTextCommands take a format-expanded text as their last argument.
var formatTextCommands = []string{"display-message", "rename-window", "rename-session"}

// formatEscapers return text that is already safe to format-expand.
var formatEscapers = []string{"FormatEscape"}

// formatArgAllowlist holds the non-constant values the guard accepts, keyed
// by "<func>: <expr>", each with the reason it is safe.
var formatArgAllowlist = map[string]string{
	// Theme colours are validated on load (theme.validateColour): only hex,
	// colourN, named colours and default/terminal get through, none of which
	// holds a '#(' or '#{'. They cannot be FormatEscaped, since that would
	// break #[fg=#rrggbb].
	`statusLineOptions: "fg=" + th.Subtle + ",bg=" + th.Base`: "theme colours validated on load",
	`statusLineOptions: format`:                                 "theme colours validated on load",
	// Callers pass format constants (windowSizeFormat and friends): the
	// display-message -p text is a format on purpose.
	`DisplayTarget: format`: "format constants from callers",
	// titleString format-escapes the project name and keeps only its own #W
	// (TestFormatArgBuildersEscapePayload).
	`applyStylingAndKeybindings: titleString(paths.DirName())`: "titleString escapes the project name",
}

// TestTmuxFormatArgsEscaped walks this package's source and fails when a
// non-constant value reaches a tmux position that format-expands without going
// through FormatEscape: a flag in formatExpandedFlags, the text of a
// formatTextCommands command, or a status-* / set-titles-string option value.
// A '#(' in such a value runs a shell command. A safe non-constant value
// belongs in formatArgAllowlist with its reason.
func TestTmuxFormatArgsEscaped(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var parsed []*ast.File
	consts := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		af, err := parser.ParseFile(fset, f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		parsed = append(parsed, af)
		for _, d := range af.Decls {
			if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.CONST {
				for _, s := range gd.Specs {
					for _, n := range s.(*ast.ValueSpec).Names {
						consts[n.Name] = true
					}
				}
			}
		}
	}
	if len(parsed) == 0 {
		t.Fatal("no source files found")
	}

	var problems []string
	used := map[string]bool{}
	for _, af := range parsed {
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			problems = append(problems, checkFormatArgs(fset, fd, consts, used)...)
		}
	}
	for _, p := range problems {
		t.Error(p)
	}
	for k := range formatArgAllowlist {
		if !used[k] {
			t.Errorf("formatArgAllowlist entry %q matches nothing: remove it", k)
		}
	}
}

// checkFormatArgs applies the TestTmuxFormatArgsEscaped rules to one function.
// Allowlist entries it applies are recorded in used.
func checkFormatArgs(fset *token.FileSet, fd *ast.FuncDecl, consts, used map[string]bool) []string {
	// Literals the function names, and locals only ever assigned a literal.
	named := map[string]bool{}
	literalLocals := map[string]bool{}
	nonLiteral := map[string]bool{}
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BasicLit:
			if s, ok := stringLit(n); ok {
				named[s] = true
			}
		case *ast.AssignStmt:
			for i, lhs := range n.Lhs {
				id, ok := lhs.(*ast.Ident)
				if !ok {
					continue
				}
				if len(n.Rhs) == len(n.Lhs) {
					if _, ok := stringLit(n.Rhs[i]); ok {
						literalLocals[id.Name] = true
						continue
					}
				}
				nonLiteral[id.Name] = true
			}
		}
		return true
	})
	for k := range nonLiteral {
		delete(literalLocals, k)
	}
	mentions := func(cmds []string) bool {
		return slices.ContainsFunc(cmds, func(c string) bool { return named[c] })
	}

	var safe func(e ast.Expr) bool
	safe = func(e ast.Expr) bool {
		switch e := e.(type) {
		case *ast.BasicLit:
			return true
		case *ast.Ident:
			return consts[e.Name] || literalLocals[e.Name]
		case *ast.ParenExpr:
			return safe(e.X)
		case *ast.BinaryExpr:
			return e.Op == token.ADD && safe(e.X) && safe(e.Y)
		case *ast.CallExpr:
			if id, ok := e.Fun.(*ast.Ident); ok {
				return slices.Contains(formatEscapers, id.Name)
			}
		}
		return false
	}

	var problems []string
	check := func(e ast.Expr, why string) {
		if safe(e) {
			return
		}
		key := fd.Name.Name + ": " + exprString(fset, e)
		if _, ok := formatArgAllowlist[key]; ok {
			used[key] = true
			return
		}
		problems = append(problems, fset.Position(e.Pos()).String()+": "+why+
			": non-constant "+exprString(fset, e)+" is format-expanded by tmux; wrap it in FormatEscape"+
			" (or add \""+key+"\" to formatArgAllowlist with the reason it is safe)")
	}

	checkSeq := func(elts []ast.Expr, isAppend bool) {
		hasText := false
		for i, e := range elts {
			s, ok := stringLit(e)
			if !ok {
				continue
			}
			if slices.Contains(formatTextCommands, s) {
				hasText = true
			}
			if i+1 >= len(elts) {
				continue
			}
			if cmds, ok := formatExpandedFlags[s]; ok && mentions(cmds) {
				check(elts[i+1], s+" value")
			}
			if strings.HasPrefix(s, "status-") || s == "set-titles-string" {
				check(elts[i+1], s+" value")
			}
		}
		// The text is the last argument, unless that is a flag or a flag's
		// value. An append continuing an argv counts when the function names
		// the command.
		if len(elts) == 0 || !(hasText || isAppend && mentions(formatTextCommands)) {
			return
		}
		last := elts[len(elts)-1]
		if s, ok := stringLit(last); ok && strings.HasPrefix(s, "-") {
			return
		}
		if len(elts) >= 2 {
			if s, ok := stringLit(elts[len(elts)-2]); ok && strings.HasPrefix(s, "-") && s != "-p" {
				return
			}
		}
		if hasText || isAppend {
			check(last, "tmux text argument")
		}
	}

	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			id, _ := n.Fun.(*ast.Ident)
			isAppend := id != nil && id.Name == "append"
			args := n.Args
			if isAppend && len(args) > 0 {
				args = args[1:]
			}
			if id != nil && (id.Name == "set" || id.Name == "setw") {
				checkSeq(args, false)
				return true
			}
			checkSeq(args, isAppend)
		case *ast.CompositeLit:
			checkSeq(n.Elts, false)
		}
		return true
	})
	return problems
}

func stringLit(e ast.Expr) (string, bool) {
	bl, ok := e.(*ast.BasicLit)
	if !ok || bl.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(bl.Value)
	return s, err == nil
}

func exprString(fset *token.FileSet, e ast.Expr) string {
	var b strings.Builder
	_ = printer.Fprint(&b, fset, e)
	return b.String()
}

// TestCheckFormatArgsCatchesUnescaped runs the guard over small functions with
// the shapes it must flag, and the escaped forms it must accept.
func TestCheckFormatArgsCatchesUnescaped(t *testing.T) {
	tests := []struct {
		name, body string
		bad        bool
	}{
		{"new-session -c raw", `return []string{"new-session", "-d", "-c", dir}`, true},
		{"new-session -c escaped", `return []string{"new-session", "-d", "-c", FormatEscape(dir)}`, false},
		{"new-window -c via append", `args := []string{"new-window"}; args = append(args, "-c", dir); return args`, true},
		{"new-window -n raw", `return []string{"new-window", "-n", name}`, true},
		{"new-window -n literal local", `name := "x"; return []string{"new-window", "-n", name}`, false},
		{"display-message -c client", `return []string{"display-message", "-c", client, "hi"}`, false},
		{"display-message text raw", `return []string{"display-message", "-c", client, msg}`, true},
		{"display-message text appended raw", `args := []string{"display-message"}; args = append(args, msg); return args`, true},
		{"display-message text appended escaped", `args := []string{"display-message"}; args = append(args, FormatEscape(msg)); return args`, false},
		{"rename-window raw", `exec.Command("tmux", "rename-window", "-t", target, name); return nil`, true},
		{"display-popup -d raw", `return []string{"display-popup", "-d", dir, "cmd"}`, true},
		{"display-menu -T raw", `return []string{"display-menu", "-T", title}`, true},
		{"list-keys -T table", `return []string{"list-keys", "-T", table}`, false},
		{"set-titles-string raw", `set("set-titles-string", "agentctl · " + project + " · #W"); return nil`, true},
		{"set-titles-string escaped", `set("set-titles-string", "agentctl · " + FormatEscape(project) + " · #W"); return nil`, false},
		{"status-format raw", `return [][2]string{{"status-format[0]", "#[fg=" + colour + "]"}}`, true},
		{"run-shell -c not expanded", `return []string{"run-shell", "-c", dir, "x"}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := "package p\nfunc probe() any {\n" + strings.ReplaceAll(tt.body, "; ", "\n") + "\n}\n"
			fset := token.NewFileSet()
			af, err := parser.ParseFile(fset, "probe.go", src, 0)
			if err != nil {
				t.Fatalf("parse: %v\n%s", err, src)
			}
			got := checkFormatArgs(fset, af.Decls[0].(*ast.FuncDecl), map[string]bool{}, map[string]bool{})
			if bad := len(got) > 0; bad != tt.bad {
				t.Errorf("flagged = %v, want %v: %v", bad, tt.bad, got)
			}
		})
	}
}

// TestPaneMenuSplitCwdHashEscaped pins the split items' cwd quoting: plain
// #{q:...} shell-quotes the path but leaves its '#' for split-window's own -c
// expansion, which runs a #() in a directory name. q;q/h doubles the '#' too.
// TestPaneMenuSplitCwdInjectionOnTmux checks the same against tmux.
func TestPaneMenuSplitCwdHashEscaped(t *testing.T) {
	for name, menu := range map[string]string{
		"agentctl menu": paneMenuAgentctlMenu,
		"viewer menu":   paneMenuViewerItems,
		"binding":       paneMenuCommand(),
	} {
		t.Run(name, func(t *testing.T) {
			if strings.Contains(menu, "#{q:pane_current_path}") {
				t.Errorf("menu uses #{q:pane_current_path} without /h:\n%s", menu)
			}
			if !strings.Contains(menu, "#{q;q/h:pane_current_path}") {
				t.Errorf("menu does not use #{q;q/h:pane_current_path}:\n%s", menu)
			}
		})
	}
}
