package hooks

import (
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/config"
)

// Regression cases for #405 (aliases hide gated commands) and #406 (a
// wrapper appends words to an exempt review dispatch).

const (
	aliasDispatch = "alias x='agentctl dispatch --agent go-engineer --prompt hi'"
	aliasCronAdd  = "alias x='agentctl cron add nightly --schedule @daily -a go-engineer -p hi'"
)

// TestValidateBash_GateBypassProbes runs each probe through ValidateBash in
// the default dispatch_approval mode: every one must reach the dispatch
// popup or be denied, never pass silently. A plain review and a plain
// --print-prompt still pass without a popup.
func TestValidateBash_GateBypassProbes(t *testing.T) {
	tests := []struct {
		name    string
		command string
		// want: "gated" (dispatch popup), "denied" (deny output) or ""
		// (silent pass).
		want string
	}{
		{"shopt alias then use", "shopt -s expand_aliases; " + aliasDispatch + "; x", "denied"},
		{"alias then use on next line", aliasDispatch + "\nx", "denied"},
		{"alias definition alone", aliasDispatch, "denied"},
		{"alias of the binary", "alias x=agentctl\nx dispatch --agent go-engineer --prompt hi", "denied"},
		{"alias with expanding body", `alias x="$CMD"` + "\nx", "denied"},
		{"zsh global alias", "alias -g D=dispatch\nagentctl D --agent go-engineer --prompt hi", "denied"},
		{"alias inside bash -c", `bash -c "alias x='agentctl dispatch --review-pr 4'"`, "denied"},
		{"alias to eval", "alias e=eval\ne agentctl dispatch --review-pr 4", "denied"},
		{"shell started with expand_aliases", "bash -O expand_aliases -c 'x'", "denied"},
		{"shopt expand_aliases alone", "shopt -s expand_aliases", "denied"},
		{"quoted alias word", "'alias' x='agentctl dispatch -p hi'\nx", "denied"},
		{"escaped alias word", `\alias x='agentctl dispatch -p hi'` + "\nx", "denied"},
		{"split-quoted alias word", "ali'a's x='agentctl dispatch -p hi'\nx", "denied"},
		{"quoted builtin alias", "'builtin' 'alias' x='agentctl dispatch -p hi'", "denied"},
		{"zsh aliases table", "aliases[x]='agentctl dispatch -a go-engineer -p hi'\neval x", "denied"},
		{"bash alias table", "BASH_ALIASES[x]='agentctl dispatch -a go-engineer -p hi'\nx", "denied"},
		{"xargs appends to review", "echo -- -a go-engineer | xargs agentctl dispatch --review-pr 4", "gated"},
		{"find -exec review", "find . -name x -exec agentctl dispatch --review-pr 4 --agent go-engineer {} +", "gated"},
		{"env wrapper review", "env agentctl dispatch --review-pr 4", "gated"},
		{"timeout wrapper review", "timeout 5 agentctl dispatch --review-pr 4", "gated"},
		{"assignment prefix review", "FOO=1 agentctl dispatch --review-pr 4", "gated"},
		{"nice wrapper review", "nice agentctl dispatch --review-pr 4", "gated"},
		{"command builtin review", "command agentctl dispatch --review-pr 4", "gated"},
		{"sudo review", "sudo agentctl dispatch --review-pr 4", "gated"},
		{"parallel review", "parallel agentctl dispatch --review-pr 4 ::: -a", "gated"},
		{"brace word in review", "agentctl dispatch --review-pr 4 {--agent,go-engineer}", "gated"},
		{"glob word in review", "agentctl dispatch --review-pr 4 --a*", "gated"},
		{"glob review value", "agentctl dispatch --review-pr 4 --agent code-review?", "gated"},
		{"xargs -I replaces help", "echo --prompt | xargs -I--help agentctl dispatch -a go-engineer --help hi", "gated"},
		{"plain review", "agentctl dispatch --review-pr 4", ""},
		{"plain print-prompt", "agentctl dispatch --print-prompt --agent go-engineer --prompt hi", ""},
		{"plain help", "agentctl dispatch --help", ""},
		{"sourced heredoc defines alias", "cat > s.sh <<'X'\nshopt -s expand_aliases\nalias g='agentctl dispatch'\ng --issue 5\nX\n. s.sh", "denied"},
		{"sourced heredoc alias only", "cat > s.sh <<'X'\nalias g='agentctl dispatch'\ng --issue 5\nX\nsource s.sh", "denied"},
		{"heredoc to a shell defines alias", "bash <<'X'\nalias g='agentctl dispatch'\ng --issue 5\nX", "denied"},
		{"data heredoc with alias line", "cat > /tmp/notes.txt <<'EOF'\nalias g='agentctl dispatch'\nshopt -s expand_aliases\nEOF", ""},
		{"harmless alias", "alias ll='ls -la'\nll", ""},
		{"alias print", "alias -p; alias ll", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gated, out := runValidateBashWith(t, &config.Config{}, tt.command)
			got := ""
			switch {
			case gated:
				got = "gated"
			case out != "":
				got = "denied"
				if decision, _ := decisionOf(t, out); decision != "deny" {
					t.Fatalf("decision %q, want deny", decision)
				}
			}
			if got != tt.want {
				t.Errorf("got %q (output %q), want %q", got, out, tt.want)
			}
		})
	}
}

// TestDispatchNeedsApproval_Wrappers pins the review and read-only
// exemptions to an agentctl run directly.
func TestDispatchNeedsApproval_Wrappers(t *testing.T) {
	tests := []struct {
		command string
		want    bool
	}{
		{"agentctl dispatch --review-pr 4", false},
		{"cd /tmp && agentctl dispatch --review-pr 4", false},
		{"/usr/local/bin/agentctl dispatch --review-pr 4 --model sonnet", false},
		{"agentctl dispatch --review-pr 4 -p 'check *.go'", false},
		{"echo -- -a go-engineer | xargs agentctl dispatch --review-pr 4", true},
		{"find . -name x -exec agentctl dispatch --review-pr 4 --agent go-engineer {} +", true},
		{"env agentctl dispatch --review-pr 4", true},
		{"timeout 5 agentctl dispatch --review-pr 4", true},
		{"FOO=1 agentctl dispatch --review-pr 4", true},
		{"'agentctl' dispatch --review-pr 4", true},
		{"agentctl dispatch --review-pr 4 {--agent,go-engineer}", true},
		{"agentctl dispatch --review-pr 4 --mod*", true},
		{"agentctl dispatch --review-pr {4,5}", true},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			if !isAgentctlDispatch(tt.command) {
				t.Fatal("not a dispatch")
			}
			if got := dispatchNeedsApproval(tt.command, config.DispatchApprovalNonReview); got != tt.want {
				t.Errorf("dispatchNeedsApproval = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestWrappedHelpIsGated checks a --help or plain-run exemption holds only
// for agentctl run directly, for every gated command family.
func TestWrappedHelpIsGated(t *testing.T) {
	tests := []struct {
		name    string
		command string
		gated   func(string) bool
		want    bool
	}{
		{"dispatch help", "agentctl dispatch --help", isAgentctlDispatch, false},
		{"xargs dispatch help", "echo --prompt | xargs -I--help agentctl dispatch -a x --help hi", isAgentctlDispatch, true},
		{"cron add help", "agentctl cron add --help", isAgentctlCronGated, false},
		{"xargs cron add help", "xargs agentctl cron add --help", isAgentctlCronGated, true},
		{"cron run", "agentctl cron run nightly", isAgentctlCronGated, false},
		{"xargs appends --force", "echo --force | xargs agentctl cron run nightly", isAgentctlCronGated, true},
		{"timeout cron run", "timeout 5 agentctl cron run nightly", isAgentctlCronGated, true},
		{"xargs cron add", "echo hi | xargs agentctl cron add nightly --schedule @daily -a go-engineer -p", isAgentctlCronGated, true},
		{"cron list", "agentctl cron list", isAgentctlCronGated, false},
		{"template help", "agentctl template add --help", isAgentctlTemplateGated, false},
		{"xargs template help", "xargs agentctl template add --help", isAgentctlTemplateGated, true},
		{"revert help", "agentctl agents revert --help", isAgentctlAgentsRevert, false},
		{"xargs revert help", "xargs agentctl agents revert --help", isAgentctlAgentsRevert, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.gated(tt.command); got != tt.want {
				t.Errorf("gated = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestCheckAliasTricks covers the alias rule on its own, including the cron
// forms and harmless aliases it must leave alone.
func TestCheckAliasTricks(t *testing.T) {
	tests := []struct {
		command string
		want    string
	}{
		{"shopt -s expand_aliases; " + aliasCronAdd + "; x", expandAliasesReason},
		{aliasCronAdd + "\nx", aliasReason},
		{"shopt -s expand_aliases; " + aliasDispatch + "; x", expandAliasesReason},
		{aliasDispatch + "\nx", aliasReason},
		{"alias x='agentctl template add t --prompt hi'\nx", aliasReason},
		{"alias c=cron\nagentctl c add nightly", aliasReason},
		{"alias x='/usr/local/bin/agentctl'", aliasReason},
		{"alias x='agent''ctl'", aliasReason},
		{`alias x='$(printf agent)ctl'`, aliasReason},
		{`alias x="ag\entctl"`, aliasReason},
		{"alias x='a*ctl'", aliasReason},
		{"alias x=bash\nx -c 'agentctl dispatch --issue 7'", aliasReason},
		{"alias x='go run . dispatch'", aliasReason},
		{"alias x=xargs", aliasReason},
		{"builtin alias x=agentctl", aliasReason},
		{`eval "alias x=agentctl"`, aliasReason},
		{`echo "$(alias x=agentctl)"`, aliasReason},
		{"shopt -qs expand_aliases", expandAliasesReason},
		{"'alias' x='agentctl dispatch -p hi'", aliasReason},
		{`\alias x='agentctl dispatch -p hi'`, aliasReason},
		{"ali'a's x='agentctl dispatch -p hi'", aliasReason},
		{"'command' alias x=agentctl", aliasReason},
		{"\"builtin\" \\alias x=agentctl", aliasReason},
		{"$A x='agentctl dispatch -p hi'", aliasReason},
		{"aliases[x]='agentctl dispatch -a go-engineer -p hi'", aliasReason},
		{"typeset -A aliases; aliases[x]=agentctl", aliasReason},
		{"aliases+=(x agentctl)", aliasReason},
		{"galiases[D]=dispatch", aliasReason},
		{"saliases[go]=agentctl", aliasReason},
		{"dis_aliases[x]=agentctl", aliasReason},
		{"BASH_ALIASES[x]='agentctl dispatch -p hi'", aliasReason},
		{"BASH_ALIASES+=([x]=agentctl)", aliasReason},
		{"declare -A BASH_ALIASES=([x]=agentctl)", aliasReason},
		{"set -A aliases x agentctl", aliasReason},
		{"printf -v 'BASH_ALIASES[x]' agentctl", aliasReason},
		{"read -A aliases <<< 'x agentctl'", aliasReason},
		{"$EDITOR notes.txt", ""},
		{`"$(go env GOPATH)/bin/golangci-lint" run --timeout=5m ./internal/hooks/`, ""},
		{"$HOME/bin/tool --out=x.txt", ""},
		{`"$PY" -m pytest -k=foo`, ""},
		{"$CC -DFOO=1 main.c", ""},
		{"$A -g x='agentctl dispatch'", aliasReason},
		{"echo aliases", ""},
		{"grep -rn BASH_ALIASES docs/", ""},
		{"alias ll='ls -la'", ""},
		{"alias gs='git status' gd='git diff'", ""},
		{"alias", ""},
		{"alias -p", ""},
		{"shopt -u expand_aliases", ""},
		{"grep -rn expand_aliases docs/", ""},
		{`git commit -m "alias x='agentctl dispatch'"`, ""},
		{"echo alias x=agentctl", ""},
		{"agentctl context set k 'alias x=agentctl'", ""},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			if got := checkAliasTricks(tt.command); got != tt.want {
				t.Errorf("checkAliasTricks = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestCheckAliasTricksUnparsable checks the text fallback for a line the
// shell parser rejects.
func TestCheckAliasTricksUnparsable(t *testing.T) {
	for _, command := range []string{
		"shopt -s expand_aliases; (",
		"alias x=agentctl; (",
	} {
		if got := checkAliasTricks(command); got == "" || !strings.HasPrefix(got, "\U0001F6D1") {
			t.Errorf("checkAliasTricks(%q) = %q, want a deny reason", command, got)
		}
	}
	if got := checkAliasTricks("alias ll='ls -la'; ("); got != "" {
		t.Errorf("harmless unparsable alias denied: %q", got)
	}
}
