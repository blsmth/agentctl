package hooks

import (
	"slices"
	"testing"

	"github.com/blsmth/agentctl/internal/config"
)

// TestSegmentIsPrintOnly pins which dispatch segments count as a read-only
// --print-prompt preview. Everything that could leave the CLI without the
// flag set fails closed.
func TestSegmentIsPrintOnly(t *testing.T) {
	tests := []struct {
		command string
		want    bool
	}{
		{"agentctl dispatch --print-prompt --issue 7", true},
		{"agentctl dispatch --agent go-engineer --prompt 'hi there' --print-prompt", true},
		{"agentctl dispatch --print-prompt --review-pr 42 --model sonnet", true},
		{"agentctl dispatch -k spec -a go-engineer --print-prompt 2>&1", true},
		{`agentctl dispatch -a go-engineer -p "$(cat brief.md)" --print-prompt`, true},
		{"agentctl dispatch --issue 7", false},
		{"agentctl dispatch --print-prompt=false --issue 7", false},
		{"agentctl dispatch --print-prompt --print-prompt=false --issue 7", false},
		{"agentctl dispatch --print-prompt=true --issue 7", false},
		{"agentctl dispatch --print-prompt --no-print-prompt --issue 7", false},
		{"agentctl dispatch '--print-prompt' --issue 7", false},
		{"agentctl dispatch --issue 7 -- --print-prompt", false},
		{"agentctl dispatch --prompt --print-prompt --agent a", false},
		{"agentctl dispatch --issue 7 --branch --print-prompt", false},
		{"agentctl dispatch --issue 7 --branch fix/x --print-prompt", true},
		{"agentctl dispatch --agent a --prompt '--print-prompt'", false},
		{"agentctl dispatch --print-prompt $FLAGS --issue 7", false},
		{`agentctl dispatch --print-prompt "$FLAG" --issue 7`, false},
		{"agentctl dispatch --print-prompt -a go-engineer -p $(cat brief.md)", false},
		{"agentctl dispatch --print-prompt -a `echo x` -p hi", false},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			segs := dispatchSegments(tt.command)
			if len(segs) != 1 {
				t.Fatalf("%d segments", len(segs))
			}
			if got := segmentIsPrintOnly(segs[0]); got != tt.want {
				t.Errorf("segmentIsPrintOnly = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestValidateBash_PrintPromptGate checks a --print-prompt preview skips the
// dispatch approval popup in every mode but stays gated whenever the same
// line also carries a dispatch that launches, however it is chained.
func TestValidateBash_PrintPromptGate(t *testing.T) {
	const preview = "agentctl dispatch --print-prompt --agent go-engineer --prompt hi"
	tests := []struct {
		name      string
		mode      string
		command   string
		wantGated bool
	}{
		{"default: preview not gated", "", preview, false},
		{"all: preview not gated", config.DispatchApprovalAll, preview, false},
		{"default: issue preview not gated", "", "agentctl dispatch --issue 7 --print-prompt", false},
		{"default: preview && dispatch gated", "", preview + " && agentctl dispatch --agent go-engineer --prompt hi", true},
		{"default: preview ; dispatch gated", "", preview + "; agentctl dispatch --issue 7", true},
		{"default: preview | dispatch gated", "", preview + " | agentctl dispatch --issue 7", true},
		{"default: preview || dispatch gated", "", preview + " || agentctl dispatch --issue 7", true},
		{"default: dispatch && preview gated", "", "agentctl dispatch --issue 7 && " + preview, true},
		{"default: preview then dispatch on next line gated", "", preview + "\nagentctl dispatch --issue 7", true},
		{"default: preview with a subshell dispatch gated", "", "bash -c 'agentctl dispatch --issue 7' && " + preview, true},
		{"all: preview && review gated", config.DispatchApprovalAll, preview + " && agentctl dispatch --review-pr 4", true},
		{"default: flag set false gated", "", "agentctl dispatch --print-prompt=false --agent go-engineer --prompt hi", true},
		{"default: flag overridden gated", "", preview + " --print-prompt=false", true},
		{"default: expanding flags gated", "", preview + " $EXTRA", true},
		{"default: brace expansion gated", "", "agentctl dispatch --print-prompt -a go-engineer -p hi --print-prom{pt,pt=false}", true},
		{"default: bare glob gated", "", preview + " *", true},
		{"default: flag glob gated", "", preview + " --p*", true},
		{"default: value glob gated", "", preview + " --print-promp?=false", true},
		{"default: unquoted glob value gated", "", "agentctl dispatch --print-prompt -a go-engineer -p *", true},
		{"default: xargs gated", "", "echo --print-prompt=false | xargs agentctl dispatch --print-prompt -p hi", true},
		{"default: find -exec gated", "", "find -- --print-prompt=false -prune -exec agentctl dispatch --print-prompt -p hi {} +", true},
		{"default: parallel gated", "", "parallel agentctl dispatch --print-prompt -p hi ::: --print-prompt=false", true},
		{"default: timeout wrapper gated", "", "timeout 5 " + preview, true},
		{"default: env assignment gated", "", "FOO=1 " + preview, true},
		{"default: quoted binary gated", "", "'agentctl' dispatch --print-prompt -a go-engineer -p hi", true},
		{"default: preview after cd not gated", "", "cd /tmp && " + preview, false},
		{"default: absolute binary preview not gated", "", "/usr/local/bin/" + preview, false},
		{"default: quoted glob in prompt not gated", "", "agentctl dispatch --print-prompt -a go-engineer -p 'check *.go'", false},
		{"default: preview attached to ( gated (fails closed)", "", "(" + preview + ")", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gated, out := runValidateBashWith(t, &config.Config{DispatchApproval: tt.mode}, tt.command)
			if gated != tt.wantGated {
				t.Errorf("dispatch gate called = %v, want %v", gated, tt.wantGated)
			}
			if out != "" {
				t.Errorf("ValidateBash wrote %q, want no output", out)
			}
		})
	}
}

// TestPrintPromptSegmentGetsNoPopupOrMarker checks that on a gated line the
// popup shows the launching dispatch, not the preview before it, and that
// approving the line records a marker only for the launching dispatch.
func TestPrintPromptSegmentGetsNoPopupOrMarker(t *testing.T) {
	const command = "agentctl dispatch --print-prompt -a x -p one && agentctl dispatch -a y -p two"
	seg := gatedDispatchSegment(command)
	if got := tokenTexts(seg); !slices.Equal(got, []string{"-a", "y", "-p", "two"}) {
		t.Errorf("popup segment = %q", got)
	}
	var recorded [][]string
	orig := recordApproval
	recordApproval = func(_ string, args []string) error {
		recorded = append(recorded, args)
		return nil
	}
	t.Cleanup(func() { recordApproval = orig })
	recordDispatchApprovals("@3", command)
	if len(recorded) != 1 || !slices.Equal(recorded[0], []string{"-a", "y", "-p", "two"}) {
		t.Errorf("recorded = %q, want only the launching dispatch", recorded)
	}
}

// tokenTexts is the words of a segment.
func tokenTexts(seg []cmdToken) []string {
	out := make([]string, len(seg))
	for i, t := range seg {
		out[i] = t.text
	}
	return out
}
