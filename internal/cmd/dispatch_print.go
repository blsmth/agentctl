package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/blsmth/agentctl/internal/dispatch"
)

// Seams for tests: what `dispatch --print-prompt` previews with.
var (
	previewLaunch = dispatch.PreviewLaunch
	previewAdhoc  = dispatch.PreviewAdhoc
)

// previewDispatch resolves opts the way RunDispatch's launch would, through
// the same request builders (issueRequest, reviewRequest, adhocRequest), and
// returns what the launch would send. It launches nothing, consumes no
// approval marker and marks no context key used. opts.Prompt must already be
// resolved.
func previewDispatch(opts DispatchOptions) (dispatch.Preview, error) {
	switch {
	case opts.ReviewPR != 0:
		req, _, err := reviewRequest(opts)
		if err != nil {
			return dispatch.Preview{}, err
		}
		return previewLaunch(req)
	case opts.Issue != 0:
		req, err := issueRequest(opts.Issue, opts.Agent, opts.Dir, opts.Model, opts.Backend, opts.Account, opts.Harness, opts.Repo, !opts.NoWorktree)
		if err != nil {
			return dispatch.Preview{}, err
		}
		return previewLaunch(req)
	default:
		return previewAdhoc(adhocRequest(opts))
	}
}

// writePreview prints a preview: a header of the resolved launch, then the
// system prompt file and the first message under their own markers.
func writePreview(w io.Writer, p dispatch.Preview) {
	orDash := func(s, none string) string {
		if s == "" {
			return none
		}
		return s
	}
	where := p.WorkDir
	switch {
	case p.Worktree:
		where += fmt.Sprintf(" (worktree to create, branch %s)", p.Branch)
	default:
		where += " (no worktree)"
	}
	fmt.Fprintln(w, "=== dispatch preview: nothing was launched ===")
	rows := [][2]string{
		{"agent", p.AgentName},
		{"agent file", orDash(p.AgentFile, "(none found: built-in or plugin agent)")},
		{"base", orDash(p.Base, "(none)")},
		{"mode", string(p.Mode)},
		{"role", string(p.Role)},
		{"model", orDash(p.Model, "(harness default)")},
		{"harness", p.Harness},
	}
	if p.Account != "" {
		rows = append(rows, [2]string{"account", p.Account})
	}
	if p.Backend != "" {
		rows = append(rows, [2]string{"backend", p.Backend})
	}
	rows = append(rows, [2]string{"workdir", where})
	for _, r := range rows {
		fmt.Fprintf(w, "%-11s %s\n", r[0]+":", r[1])
	}
	if p.TaskInSystem {
		fmt.Fprintln(w, "note:       the task was too large for the first message and is at the end of the system prompt")
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "=== system prompt ===")
	fmt.Fprintln(w, strings.TrimRight(p.System, "\n"))
	fmt.Fprintln(w)
	fmt.Fprintln(w, "=== first message ===")
	if p.Message == "" {
		fmt.Fprintln(w, "(none: the agent starts interactively)")
		return
	}
	fmt.Fprintln(w, strings.TrimRight(p.Message, "\n"))
}

// CheckPrintPromptArgs refuses a --print-prompt=VALUE word among the
// dispatch arguments in argv (the words after "dispatch"). Kong keeps the
// last value of a bool flag, so `--print-prompt ... --print-prompt=false`
// would launch, while the dispatch_approval hook passes a line carrying a
// bare --print-prompt without a popup. A word added where the hook cannot
// see it (a glob, brace expansion, xargs) must not be able to unset the
// flag, so only the bare form is accepted.
func CheckPrintPromptArgs(argv []string) error {
	for _, a := range dispatchArgsFrom(argv) {
		if strings.HasPrefix(a, "--print-prompt=") {
			return fmt.Errorf("%q: --print-prompt takes no value; pass the bare flag, or leave it out to launch", a)
		}
	}
	return nil
}
