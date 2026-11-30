package hooks

import (
	"strconv"
	"strings"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/dispatchplan"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// The dispatch_approval_projects override (config.DispatchApprovalFor) picks
// the dispatch_approval mode per project. A project set to "off" must not
// become a free launcher into other repos, so a dispatch is judged by the
// strictest mode of every project involved: the issuing session's (the
// Bash cwd's and the window's recorded work dir's), and every directory the
// dispatch may run in. When the line can run the dispatch somewhere this
// scan cannot see (a cd or env before it, an expanded flag, a --repo that
// is not the target's GitHub repo, an invocation through xargs), the global
// mode applies on top.

// askingWindowWorkDir returns the asking window's recorded work dir, or ""
// when there is no window or no record. A var for tests.
var askingWindowWorkDir = func() string {
	id := resolveHookWindowID()
	if id == "" {
		return ""
	}
	ws, err := windowstate.Read(id)
	if err != nil {
		return ""
	}
	return ws.WorkDir
}

// dispatchApprovalMode returns the dispatch_approval mode the dispatches in
// command are gated under, from cwd (the Bash tool's directory). Without
// dispatch_approval_projects entries it is cfg's global mode.
func dispatchApprovalMode(cfg *config.Config, command, cwd string) string {
	global := cfg.EffectiveDispatchApproval()
	if len(cfg.DispatchApprovalProjects) == 0 {
		return global
	}
	dirs := []string{cwd}
	if wd := askingWindowWorkDir(); wd != "" {
		dirs = append(dirs, wd)
	}
	unresolved := lineChangesContext(command)
	for _, inv := range dispatchInvocations(command) {
		if inv.readOnly() {
			continue
		}
		in, repo, ok := segmentPlanInput(inv.seg, cwd)
		if !ok || !inv.leads {
			unresolved = true
			continue
		}
		targets := dispatchplan.TargetDirs(cfg, in)
		dirs = append(dirs, targets...)
		if dispatchplan.RepoOutside(repo, targets...) {
			unresolved = true
		}
	}
	mode := dispatchplan.ApprovalMode(cfg, dirs...)
	if unresolved {
		mode = config.StricterDispatchApproval(mode, global)
	}
	return mode
}

// knownShortFlags are the dispatch short flags written as their own word.
var knownShortFlags = map[string]bool{"-a": true, "-i": true, "-p": true, "-k": true, "-m": true, "-h": true}

// segmentPlanInput reads the flags of a dispatch segment that decide where
// it runs (--dir, --agent, --template, --issue, --review-pr) and its --repo.
// The last occurrence wins, as in the CLI. ok is false when the segment
// cannot be read the way the CLI will see it: an expanding or glob word in
// flag position or as one of those values, an attached short flag, "--",
// or a --template that does not load.
func segmentPlanInput(seg []cmdToken, cwd string) (in dispatchplan.Input, repo string, ok bool) {
	in.Cwd = cwd
	var template string
	for i := 0; i < len(seg); i++ {
		t := seg[i]
		if t.expands || t.pattern {
			return in, "", false
		}
		name, value, hasEq := t.text, cmdToken{}, false
		if n, v, cut := cutFlag(t.text); cut {
			name, value, hasEq = n, cmdToken{text: v, quoted: t.quoted}, true
		}
		switch {
		case name == "--":
			return in, "", false
		case strings.HasPrefix(name, "-") && !strings.HasPrefix(name, "--") && !knownShortFlags[name]:
			return in, "", false // -ax: an attached short value
		}
		if !hasEq {
			if !isDispatchValueFlag(name) {
				continue
			}
			if i+1 >= len(seg) {
				return in, "", false
			}
			i++
			value = seg[i]
		}
		if value.expands || value.pattern {
			switch name {
			case "--dir", "--agent", "-a", "--template", "--repo", "--issue", "-i", "--review-pr":
				return in, "", false
			}
		}
		switch name {
		case "--dir":
			in.Dir = value.text
		case "--agent", "-a":
			in.Agent = value.text
		case "--template":
			template = value.text
		case "--repo":
			repo = value.text
		case "--issue", "-i":
			in.Issue, _ = strconv.Atoi(value.text)
		case "--review-pr":
			in.ReviewPR, _ = strconv.Atoi(value.text)
		}
	}
	if template != "" {
		t, err := templateLoad(template, cwd)
		if err != nil {
			return in, "", false
		}
		in.TemplateAgent, in.TemplateDir = t.Agent, t.ExpandedDir()
	}
	return in, repo, true
}
