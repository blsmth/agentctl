package hooks

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/dispatchplan"
	"github.com/blsmth/agentctl/internal/harness"
	"github.com/blsmth/agentctl/internal/issueprompt"
	"github.com/blsmth/agentctl/internal/launchopts"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/paths"
	"github.com/blsmth/agentctl/internal/prompttemplate"
	"github.com/blsmth/agentctl/internal/remoteapproval"
	"github.com/blsmth/agentctl/internal/textutil"
	"github.com/blsmth/agentctl/internal/windowstate"
	"github.com/blsmth/agentctl/internal/worktree"
)

// dispatchFlags are the flags of a gated dispatch that decide where and how
// it runs.
type dispatchFlags struct {
	plan    dispatchplan.Input
	account string
	// branch is --branch, the new branch a worktree launch is created on.
	branch string
}

// parseDispatchPlanFlags reads the where/how flags of the gated dispatch in
// command. The last occurrence of a flag wins, as in the CLI; the values of
// other value flags (a prompt mentioning --dir) are skipped.
func parseDispatchPlanFlags(command string) dispatchFlags {
	var f dispatchFlags
	tokens := dispatchTokens(command)
	str := map[string]*string{
		"--agent": &f.plan.Agent, "-a": &f.plan.Agent,
		"--dir": &f.plan.Dir, "--model": &f.plan.Model, "-m": &f.plan.Model,
		"--backend": &f.plan.Backend, "--harness": &f.plan.Harness, "--account": &f.account,
		"--branch": &f.branch,
	}
	num := map[string]*int{"--issue": &f.plan.Issue, "-i": &f.plan.Issue, "--review-pr": &f.plan.ReviewPR}
	set := func(name, value string) {
		if p, ok := str[name]; ok {
			*p = value
		} else if p, ok := num[name]; ok {
			*p, _ = strconv.Atoi(value)
		}
	}
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "--no-worktree" {
			f.plan.NoWorktree = true
			continue
		}
		if name, value, ok := strings.Cut(tok, "="); ok && strings.HasPrefix(name, "--") {
			if name == "--no-worktree" {
				// Kong parses the value (strconv.ParseBool); a bad one fails
				// the CLI, so it changes nothing here.
				if b, err := strconv.ParseBool(value); err == nil {
					f.plan.NoWorktree = b
				}
				continue
			}
			set(name, value)
			continue
		}
		if isDispatchValueFlag(tok) && i+1 < len(tokens) {
			set(tok, tokens[i+1])
			i++
		}
	}
	return f
}

// askingCwd is the directory the dispatch command runs in: the Bash tool's
// cwd from the payload, else the asking window's recorded work dir (resolved
// from the pane, not from inherited AGENTCTL_* env), else this process's.
func askingCwd(payloadCwd string) string {
	if payloadCwd != "" {
		return payloadCwd
	}
	if id := resolveHookWindowID(); id != "" {
		if ws, err := windowstate.Read(id); err == nil && ws.WorkDir != "" {
			return ws.WorkDir
		}
	}
	cwd, _ := os.Getwd()
	return cwd
}

// dirChangedFirst is the DirSource shown when the dispatch dir depends on a
// cwd the command line may change before the dispatch runs.
const dirChangedFirst = "command changes dir first"

// accountDirUnknown is the Account shown when the account would resolve
// against a dir that is not known (see dirChangedFirst). An explicit
// --account or agents.<name>.account wins over account_rules, so those are
// still resolved.
const accountDirUnknown = "unknown (command changes dir first)"

// resolveDispatchDetails works out where and how the dispatch in command will
// run, for the approval popup and the phone. Best effort: it never fails or
// panics (a panic would make the hook exit non-blocking and let the dispatch
// run unapproved), and anything it cannot resolve is left empty.
// tmpl is the resolved `--template`, or nil; its agent, model and dir fill
// the flags left unset.
func resolveDispatchDetails(cfg *config.Config, command, cwd string, tmpl *prompttemplate.Template) remoteapproval.Details {
	return resolveDispatchDetailsFor(cfg, command, cwd, tmpl, agentOverride{})
}

// agentOverride says which agent an issue dispatch without --agent launches,
// as learned from the fetched issue's labels (display only, never policy).
// The zero value changes nothing.
type agentOverride struct {
	// name is the agent the labels infer.
	name string
	// unknown is set when the issue could not be fetched, so the agent is not
	// known: its rows are not filled from the default agent.
	unknown bool
}

// agentUnknownText is the Agent row when the issue labels are unavailable.
const agentUnknownText = "unknown (issue labels unavailable)"

// resolveDispatchDetailsFor is resolveDispatchDetails with an issue-label
// agent override.
func resolveDispatchDetailsFor(cfg *config.Config, command, cwd string, tmpl *prompttemplate.Template, ov agentOverride) (d remoteapproval.Details) {
	defer func() {
		if r := recover(); r != nil {
			logging.Log("hook-validate-bash: resolving dispatch details panicked: %v", r)
			d = remoteapproval.Details{}
		}
	}()
	return dispatchDetailsFor(cfg, command, cwd, tmpl, ov)
}

// dispatchDetails is resolveDispatchDetails without the panic guard. When
// the gated dispatch is not a real invocation (dispatchParsed), it resolves
// nothing and returns Details{Unparsed: true}.
func dispatchDetails(cfg *config.Config, command, cwd string, tmpl *prompttemplate.Template) remoteapproval.Details {
	return dispatchDetailsFor(cfg, command, cwd, tmpl, agentOverride{})
}

func dispatchDetailsFor(cfg *config.Config, command, cwd string, tmpl *prompttemplate.Template, ov agentOverride) remoteapproval.Details {
	if !dispatchParsed(command) {
		return remoteapproval.Details{Unparsed: true}
	}
	f := parseDispatchPlanFlags(command)
	f.plan.Cwd = cwd
	// Only an issue dispatch with no agent from --agent or a template takes
	// the labels' agent; those two still win, as in the CLI.
	labelAgent := f.plan.Issue > 0 && f.plan.ReviewPR == 0 && f.plan.Agent == "" && (tmpl == nil || tmpl.Agent == "")
	if labelAgent && !ov.unknown {
		f.plan.Agent = ov.name
	}
	if tmpl != nil {
		f.plan.TemplateAgent, f.plan.TemplateModel, f.plan.TemplateDir = tmpl.Agent, tmpl.Model, tmpl.ExpandedDir()
	}
	p := dispatchplan.Resolve(cfg, f.plan)

	d := remoteapproval.Details{
		Agent:          p.Agent,
		AgentSource:    p.AgentSource,
		Model:          p.Model,
		ModelSource:    p.ModelSource,
		Backend:        p.Backend,
		PermissionMode: p.PermissionMode,
		Mode:           planModeText(p, f.plan),
		Worktree:       "worktree",
		Template:       templateName(tmpl),
	}
	switch {
	case !p.Worktree:
		d.Worktree = "no worktree"
	case f.branch != "":
		d.Worktree = worktreeBranchText(f.branch)
	}
	if d.Model == "" {
		d.Model = "default"
	}
	if p.BackendErr != "" {
		d.Backend += " (not configured)"
	}
	switch {
	case p.HarnessErr != "":
		d.Harness = p.Harness + " (unknown)"
	case p.Harness != harness.Claude:
		d.Harness = p.Harness
	}
	// Something before the dispatch (cd, pushd, a subshell, ...) may change
	// the cwd, so a dir that depends on it is not known: say so rather than
	// name the asking project with confidence.
	dirGiven := f.plan.Dir
	if p.DirSource == dispatchplan.SourceTemplate {
		dirGiven = f.plan.TemplateDir
	}
	cwdDependent := p.DirSource == dispatchplan.SourceCwd ||
		((p.DirSource == dispatchplan.SourceFlag || p.DirSource == dispatchplan.SourceTemplate) &&
			!filepath.IsAbs(paths.ExpandHome(dirGiven)))
	dirUnknown := cwdDependent && lineChangesContext(command)
	if dirUnknown {
		d.DirSource = dirChangedFirst
	} else if root := dispatchplan.ProjectRoot(p.WorkDir); root != "" {
		d.Project = filepath.Base(root)
		d.Dir = dispatchplan.AbbrevHome(p.WorkDir)
		d.DirSource = p.DirSource
		if asking := dispatchplan.ProjectRoot(cwd); asking != "" {
			d.AskingProject = filepath.Base(asking)
			d.OtherProject = asking != root
		}
	}
	if labelAgent && ov.name != "" && !ov.unknown {
		d.AgentSource = dispatchplan.SourceLabels
	}
	if !p.Accounts && p.HarnessErr == "" && p.Harness != "" && f.account != "" {
		// An explicit --account makes the launch fail on such a harness.
		d.Account = unsupportedText(f.account, p.Harness, true)
	}
	switch {
	case p.BackendRejected != "":
		// An explicit --backend is refused by the launch on a harness
		// without backends; only an agent-config backend is ignored.
		d.Backend = unsupportedText(p.BackendRejected, p.Harness, true)
	case p.BackendIgnored != "":
		d.Backend = unsupportedText(p.BackendIgnored, p.Harness, false)
	}
	if labelAgent && ov.unknown {
		// The agent is not known, so nothing read from the default agent's
		// config is shown as if it were the launch's.
		d.Agent, d.AgentSource = agentUnknownText, ""
		d.Model, d.ModelSource, d.PermissionMode = "", "", ""
		d.Harness = ""
		if f.plan.Harness != "" {
			d.Harness = f.plan.Harness
			if p.HarnessErr != "" {
				d.Harness += " (unknown)"
			}
		}
		if m := f.plan.Model; m != "" && m != launchopts.Inherit {
			d.Model, d.ModelSource = m, dispatchplan.SourceFlag
		}
		d.Backend = ""
		if f.plan.Backend != "" {
			d.Backend = f.plan.Backend
		}
		d.Account = ""
		if d.DirSource == dispatchplan.SourceConfig {
			d.Project, d.Dir, d.AskingProject, d.OtherProject = "", "", "", false
			d.DirSource = agentUnknownText
		}
		return d
	}
	if p.Accounts && cfg.HasAccounts() {
		if dirUnknown && f.account == "" && cfg.ForAgent(p.Agent).Account == "" {
			// account_rules match the target dir, which is not known.
			d.Account = accountDirUnknown
		} else {
			d.Account = previewAccount(cfg, f.account, p.Agent, p.WorkDir)
		}
	}
	return d
}

// unsupportedText marks a value the harness does not support: an explicit
// flag makes the launch fail, a configured value is ignored. value comes from
// the command line, so it is cleaned and capped; the wording is fixed.
func unsupportedText(value, harnessName string, fails bool) string {
	value = textutil.Truncate(issueprompt.Clean(value, false), 40, "…")
	if fails {
		return value + " (not supported by " + harnessName + ", the dispatch will fail)"
	}
	return value + " (not supported by " + harnessName + ", ignored)"
}

// worktreeBranchText is the Worktree detail of a dispatch with --branch: the
// branch it will push, shown only when it is a name the CLI accepts (which
// rules out control characters and shell metacharacters reaching the popup).
func worktreeBranchText(branch string) string {
	if worktree.ValidateBranchName(branch) != nil {
		return "worktree, invalid --branch (the dispatch will refuse it)"
	}
	return "worktree on new branch " + branch
}

// planModeText describes the dispatch mode for the approval.
func planModeText(p dispatchplan.Plan, in dispatchplan.Input) string {
	switch p.Mode {
	case dispatchplan.ModeIssue:
		return fmt.Sprintf("issue #%d", in.Issue)
	case dispatchplan.ModeReviewPR:
		return fmt.Sprintf("review PR #%d", in.ReviewPR)
	}
	return "ad-hoc"
}
