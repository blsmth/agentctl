// Package agentlint checks agent definitions for mistakes that have bitten
// before: an orchestrator without role: orchestrator, an extends that does
// not resolve, a missing @shared include, a stale agent-registry.md, an
// agents dir cluttered with subdirectories that slow Claude Code's scan.
package agentlint

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/blsmth/agentctl/internal/agent"
	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/launchopts"
	"github.com/blsmth/agentctl/internal/paths"
)

// Severity of a finding. Only errors fail the command.
type Severity string

const (
	Error   Severity = "error"
	Warning Severity = "warning"
)

// Finding is one problem with one agent definition.
type Finding struct {
	Severity Severity `json:"severity"`
	Agent    string   `json:"agent"`
	File     string   `json:"file"`
	Message  string   `json:"message"`
}

// String is the one-line output form.
func (f Finding) String() string {
	return fmt.Sprintf("%s %s %s: %s", f.Severity, f.Agent, f.File, f.Message)
}

// Count returns the number of errors and warnings in fs.
func Count(fs []Finding) (errs, warns int) {
	for _, f := range fs {
		if f.Severity == Error {
			errs++
		} else {
			warns++
		}
	}
	return errs, warns
}

// Run lints every agent discovery finds over agent.ProjectDirs(cfg, cwd).
// Findings come project-first (agents defined in cwd's .claude/agents), then
// the rest in discovery order, then registry-index findings, then agents
// dirs holding clutter (LintDirs).
func Run(cfg *config.Config, cwd string) ([]Finding, error) {
	projectDirs := agent.ProjectDirs(cfg, cwd)
	agents, err := agent.DiscoverAll(cfg, projectDirs)
	if err != nil {
		return nil, fmt.Errorf("discovering agents: %w", err)
	}
	return append(Lint(agents, cwd), LintDirs(agentDirs(projectDirs))...), nil
}

// Lint checks an existing discovery result. cwd only orders the output.
func Lint(agents []agent.Agent, cwd string) []Finding {
	proj, rest := agent.SplitByProject(agents, cwd)
	var out []Finding
	for _, a := range append(proj, rest...) {
		out = append(out, lintAgent(a, agents)...)
	}
	return append(out, lintRegistry(agents)...)
}

var orchestrateRe = regexp.MustCompile(`agentctl\s+dispatch\b`)

// notOrchestrateRe matches a line that names `agentctl dispatch` without
// running one: `--print-prompt` launches nothing, and a prohibition ("never
// dispatch", "do not run agentctl dispatch") is the opposite of orchestrating.
var notOrchestrateRe = regexp.MustCompile(`(?i)--print-prompt|\b(never|do not|don't|must not|mustn't)\b`)

// orchestrates reports whether text has a line that runs `agentctl dispatch`.
func orchestrates(text string) bool {
	for line := range strings.SplitSeq(text, "\n") {
		if orchestrateRe.MatchString(line) && !notOrchestrateRe.MatchString(line) {
			return true
		}
	}
	return false
}

func lintAgent(a agent.Agent, all []agent.Agent) []Finding {
	var out []Finding
	add := func(sev Severity, format string, args ...any) {
		out = append(out, Finding{sev, a.Name, a.FilePath, fmt.Sprintf(format, args...)})
	}

	data, err := os.ReadFile(a.FilePath)
	if err != nil {
		add(Error, "cannot read definition: %v", err)
		return out
	}
	fm, _ := agent.ParseFrontmatter(data) // discovery parsed it already
	body, _ := agent.ReadBody(a.FilePath)

	// 1. Orchestrates without role: orchestrator.
	if a.Role != agent.RoleOrchestrator && hasTool(a.Tools, "Agent", "SendMessage") &&
		orchestrates(body+"\n"+a.BaseBody) {
		add(Error, "orchestrates (tools include Agent or SendMessage and the body runs `agentctl dispatch`) but has no `role: orchestrator`; phone and hub launches get the worker wrapper")
	}

	// 2. extends.
	if fm.Extends != "" {
		switch {
		case !agent.ValidName(fm.Extends):
			add(Error, "extends %q is not a valid agent name; it is ignored", fm.Extends)
		case a.BasePath == "":
			add(Error, "%s", agent.UnresolvedExtendsReason(a))
		default:
			trusted, msg := agent.BaseCheck(a, all)
			switch {
			case !trusted:
				add(Error, "%s", msg)
			case msg != "":
				add(Warning, "%s", msg)
			}
		}
	}

	// 3. Unknown role, invalid model.
	switch fm.Role {
	case "", agent.RoleOrchestrator, agent.RoleWorker, agent.RoleReporter:
	default:
		add(Warning, "unknown role %q (want %s, %s or %s); it is ignored", fm.Role, agent.RoleOrchestrator, agent.RoleWorker, agent.RoleReporter)
	}
	if fm.Model != "" && fm.Model != launchopts.Inherit && !launchopts.ValidModel(fm.Model) {
		add(Warning, "invalid model %q", fm.Model)
	}
	if fm.Name != "" && !agent.ValidName(fm.Name) {
		add(Warning, "invalid name %q", fm.Name)
	}

	// 4. @shared includes that do not exist.
	if _, missing := agent.ExpandSharedRefs(body); len(missing) > 0 {
		for _, ref := range missing {
			add(Warning, "@%s does not exist", ref)
		}
	}

	// 6. Shadowing.
	if m := agent.ShadowMessage(a); m != "" {
		add(Warning, "%s", m)
	}
	return out
}

// hasTool reports whether tools lists any of names, bare or restricted
// (`Agent(worker)`). A missing or empty tools: value means all tools, which
// includes them.
func hasTool(tools string, names ...string) bool {
	if strings.TrimSpace(tools) == "" {
		return true
	}
	depth, start := 0, 0
	check := func(end int) bool {
		t := strings.TrimSpace(tools[start:end])
		base, _, _ := strings.Cut(t, "(")
		return slices.Contains(names, strings.TrimSpace(base))
	}
	for i, r := range tools {
		switch r {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',', '\n':
			if depth == 0 {
				if check(i) {
					return true
				}
				start = i + 1
			}
		}
	}
	return check(len(tools))
}

// registryRowRe captures the backticked agent name and the second column.
var registryRowRe = regexp.MustCompile("^\\s*\\|\\s*`([^`]+)`(?: \\(local\\))?\\s*\\|\\s*([^|]*?)\\s*\\|")

// lintRegistry compares agent-registry.md's rows with the global agent
// files. A missing registry file skips the check.
func lintRegistry(agents []agent.Agent) []Finding {
	path := agent.RegistryIndexPath()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	rows := map[string]bool{}
	repos := map[string]string{} // row name -> repo dir, for project-agent rows
	var order []string
	inAgentTable := false
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") {
			inAgentTable = false // a table ends at the first non-table line
			continue
		}
		first, _, _ := strings.Cut(strings.TrimLeft(trimmed, "| "), "|")
		first = strings.TrimSpace(first)
		switch {
		case strings.Trim(first, "-: ") == "":
			continue // separator row
		case first == "Agent":
			inAgentTable = true // header of an agents table
			continue
		}
		m := registryRowRe.FindStringSubmatch(line)
		if m == nil || !inAgentTable {
			continue
		}
		name := strings.TrimSuffix(strings.TrimSpace(m[1]), " (local)")
		if !rows[name] {
			rows[name] = true
			order = append(order, name)
		}
		if repo := strings.Trim(m[2], "` "); strings.HasPrefix(repo, "~") || strings.HasPrefix(repo, "/") {
			repos[name] = repo
		}
	}
	have := map[string]bool{}
	var out []Finding
	for _, a := range agents {
		have[a.Name] = true
		if a.Scope == agent.ScopeGlobal && !rows[a.Name] {
			out = append(out, Finding{Warning, a.Name, a.FilePath, "has no row in agent-registry.md"})
		}
	}
	for _, name := range order {
		if repo, ok := repos[name]; ok {
			// A project-agents row: the file lives in that repo, not the global dir.
			if _, err := os.Stat(filepath.Join(paths.ExpandHome(repo), ".claude", "agents", name+".md")); err == nil {
				continue
			}
		}
		if !have[name] {
			out = append(out, Finding{Warning, name, path, "agent-registry.md names an agent with no file"})
		}
	}
	return out
}
