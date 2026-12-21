package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/kong"

	"github.com/blsmth/agentctl/internal/dispatch"
)

var (
	preambleCmdRe  = regexp.MustCompile("`(agentctl [^`]*)`")
	preambleWordRe = regexp.MustCompile(`^[a-z][a-z-]*$`)
	preambleFlagRe = regexp.MustCompile(`--[a-z][a-z-]*`)
	contextCaseRe  = regexp.MustCompile(`case "([a-z-]+)"`)
)

// nodeHasFlag reports whether flag name is declared on n or any ancestor.
func nodeHasFlag(n *kong.Node, name string) bool {
	for ; n != nil; n = n.Parent {
		for _, f := range n.Flags {
			if f.Name == name {
				return true
			}
		}
	}
	return false
}

func findChild(n *kong.Node, word string) *kong.Node {
	for _, c := range n.Children {
		if c.Type != kong.CommandNode {
			continue
		}
		if c.Name == word {
			return c
		}
		for _, a := range c.Aliases {
			if a == word {
				return c
			}
		}
	}
	return nil
}

// checkInvocation validates one backticked `agentctl ...` span against the
// Kong model and returns a problem description, or "".
func checkInvocation(model *kong.Node, ctxCases map[string]bool, span string) string {
	fields := strings.Fields(span)[1:] // drop "agentctl"
	if len(fields) == 0 || strings.HasSuffix(fields[0], ":") {
		return "" // "agentctl status:" is a line prefix, not a command
	}
	node := model
	var path []string
	for i, w := range fields {
		if !preambleWordRe.MatchString(w) {
			break
		}
		if node == model || node.Name != "context" {
			if child := findChild(node, w); child != nil {
				node = child
				path = append(path, w)
				continue
			}
			if node == model || len(node.Children) > 0 && node.DefaultCmd == nil && !hasArgs(node) {
				return "unknown command " + strings.Join(append(path, w), " ")
			}
			break
		}
		// context takes raw args: subcommands come from internal/cmd/context.go.
		if i > 0 && !ctxCases[w] {
			return "context does not accept subcommand " + w
		}
		break
	}
	if node.Name == "context" && node != model {
		for _, f := range preambleFlagRe.FindAllString(span, -1) {
			if !ctxCases[f] {
				return "context does not accept " + f
			}
		}
		return ""
	}
	// A bare parent command runs its default subcommand, so its flags count.
	if node.DefaultCmd != nil {
		node = node.DefaultCmd
	}
	for _, f := range preambleFlagRe.FindAllString(span, -1) {
		if !nodeHasFlag(node, strings.TrimPrefix(f, "--")) {
			return "unknown flag " + f + " for `agentctl " + strings.Join(path, " ") + "`"
		}
	}
	return ""
}

func hasArgs(n *kong.Node) bool { return len(n.Positional) > 0 }

func TestPreamblesMatchCLI(t *testing.T) {
	var cli CLI
	k, err := kong.New(&cli, kong.Name("agentctl"))
	if err != nil {
		t.Fatalf("kong.New: %v", err)
	}
	src, err := os.ReadFile(filepath.Join(repoRoot(t), "internal", "cmd", "context.go"))
	if err != nil {
		t.Fatal(err)
	}
	ctxCases := map[string]bool{}
	for _, m := range contextCaseRe.FindAllStringSubmatch(string(src), -1) {
		ctxCases[m[1]] = true
		ctxCases["--"+m[1]] = true // flags appear as case "--agent"; tolerate both forms
	}
	for _, sub := range []string{"set", "get", "list", "clear", "prune"} {
		if !ctxCases[sub] {
			t.Fatalf("context.go no longer handles %q; update the preamble guard", sub)
		}
	}

	for name, text := range dispatch.AllPreambles() {
		spans := preambleCmdRe.FindAllStringSubmatch(text, -1)
		if len(spans) == 0 && !strings.Contains(name, "Section") {
			t.Errorf("%s: no agentctl invocations found; the extractor is broken", name)
		}
		for _, m := range spans {
			if msg := checkInvocation(k.Model.Node, ctxCases, m[1]); msg != "" {
				t.Errorf("%s: `%s`: %s", name, m[1], msg)
			}
		}
	}
}

// contextCases reads the context subcommands and flags from internal/cmd.
func contextCases(t *testing.T) map[string]bool {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(repoRoot(t), "internal", "cmd", "context.go"))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]bool{}
	for _, m := range contextCaseRe.FindAllStringSubmatch(string(src), -1) {
		cases[m[1]] = true
		cases["--"+m[1]] = true
	}
	return cases
}

// pluginInvocations returns the `agentctl ...` spans of a markdown file: the
// backticked ones plus lines of fenced code blocks that start with agentctl.
func pluginInvocations(text string) []string {
	var spans []string
	inFence := false
	for line := range strings.Lines(text) {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			if strings.HasPrefix(trimmed, "agentctl ") {
				spans = append(spans, trimmed)
			}
			continue
		}
		for _, m := range preambleCmdRe.FindAllStringSubmatch(line, -1) {
			spans = append(spans, m[1])
		}
	}
	return spans
}

// TestPluginDocsMatchCLI fails when a plugin markdown file (slash commands,
// skills) names an agentctl subcommand or flag the CLI does not have.
func TestPluginDocsMatchCLI(t *testing.T) {
	var cli CLI
	k, err := kong.New(&cli, kong.Name("agentctl"))
	if err != nil {
		t.Fatalf("kong.New: %v", err)
	}
	ctxCases := contextCases(t)
	root := filepath.Join(repoRoot(t), "plugin")
	files, spans := 0, 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".md" {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files++
		rel, _ := filepath.Rel(root, path)
		for _, span := range pluginInvocations(string(b)) {
			spans++
			if msg := checkInvocation(k.Model.Node, ctxCases, span); msg != "" {
				t.Errorf("plugin/%s: `%s`: %s", rel, span, msg)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files == 0 || spans == 0 {
		t.Fatalf("scanned %d plugin files, %d invocations; the extractor is broken", files, spans)
	}
}

func TestPluginInvocations(t *testing.T) {
	text := "Run `agentctl status peek <ref>` or `--flag`.\n```bash\nagentctl logs <a>\necho agentctl x\n```\n"
	got := pluginInvocations(text)
	want := []string{"agentctl status peek <ref>", "agentctl logs <a>"}
	if !slices.Equal(got, want) {
		t.Fatalf("pluginInvocations = %q, want %q", got, want)
	}
}

func TestCheckInvocation(t *testing.T) {
	var cli CLI
	k, err := kong.New(&cli, kong.Name("agentctl"))
	if err != nil {
		t.Fatal(err)
	}
	ctxCases := map[string]bool{"set": true, "get": true, "list": true, "clear": true, "prune": true, "--agent": true, "--tag": true}
	tests := []struct {
		span string
		bad  bool
	}{
		{"agentctl dispatch --issue <N>", false},
		{"agentctl status peek @N [--lines N]", false},
		{"agentctl status list [--json] [--blocked]", false},
		{"agentctl tickets", false},
		{"agentctl context set <key> <value> --agent <name> --tag <t>", false},
		{"agentctl status:", false},
		{"agentctl send @N hi", true},
		{"agentctl dispatch --nonsense", true},
		{"agentctl status peek @N --nope", true},
		{"agentctl context frobnicate x", true},
		{"agentctl context set k v --bogus", true},
	}
	for _, tt := range tests {
		t.Run(tt.span, func(t *testing.T) {
			got := checkInvocation(k.Model.Node, ctxCases, tt.span)
			if (got != "") != tt.bad {
				t.Fatalf("checkInvocation(%q) = %q, bad=%v", tt.span, got, tt.bad)
			}
		})
	}
}
