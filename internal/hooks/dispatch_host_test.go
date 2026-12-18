package hooks

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/config"
	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/dispatchapproval"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/remoteapproval"
)

// stubHosts makes names the paired hosts, plan the host's plan answer, and
// every checkout's repo o/r.
func stubHosts(t *testing.T, plan func(hosts.DispatchRequest) (hosts.DispatchPlan, error), names ...string) *[]hosts.DispatchRequest {
	t.Helper()
	var reqs []hosts.DispatchRequest
	origRecord, origPlan, origRepo := hostRecord, hostPlan, hostRepoOf
	hostRecord = func(name string) (hosts.Host, error) {
		if slices.Contains(names, name) {
			return hosts.Host{Name: name, Scopes: []string{hosts.ScopeDispatch}}, nil
		}
		return hosts.Host{}, errors.New("no such host")
	}
	hostPlan = func(_ context.Context, _ hosts.Host, req hosts.DispatchRequest) (hosts.DispatchPlan, error) {
		reqs = append(reqs, req)
		return plan(req)
	}
	hostRepoOf = func(string) string { return "o/r" }
	t.Cleanup(func() { hostRecord, hostPlan, hostRepoOf = origRecord, origPlan, origRepo })
	return &reqs
}

// setContextKey stores key in the (test-isolated) context store the hook
// resolves --prompt-key from.
func setContextKey(t *testing.T, key, content string) {
	t.Helper()
	ctxstore.Init()
	if err := ctxstore.Set(key, ctxstore.Entry{Content: content}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctxstore.Delete(key) })
}

func clonedPlan(req hosts.DispatchRequest) (hosts.DispatchPlan, error) {
	return hosts.DispatchPlan{
		Details: remoteapproval.Details{
			Project: "r", Dir: "~/code/r", DirSource: "host clone", Agent: req.Agent, AgentSource: "global",
			Model: "default", Mode: hostPlanMode(req), Worktree: "worktree", PermissionMode: "auto",
			AskingProject: "should-be-cleared", OtherProject: true,
		},
		ResolvedDir: "/home/b/code/r", RepoCloned: true,
	}, nil
}

func TestDispatchTargetsHost(t *testing.T) {
	tests := []struct {
		cmd  string
		want bool
	}{
		{"agentctl dispatch --host homelab --issue 4", true},
		{"agentctl dispatch --host=homelab --issue 4", true},
		{"agentctl dispatch --issue 4 --agent x --host homelab", true},
		{"cd /x && agentctl dispatch --host homelab --issue 4", true},
		{"agentctl context set k v && agentctl dispatch --host homelab -k k -a x", true},
		{"echo --issue 4 | xargs agentctl dispatch --host homelab", true},
		{"agentctl dispatch --issue 4", false},
		// A prompt that mentions the flag is not the flag.
		{"agentctl dispatch -a x --prompt --host", false},
		{"agentctl dispatch -a x --prompt '--host homelab'", false},
		// Help launches nothing.
		{"agentctl dispatch --host homelab --help", false},
	}
	for _, tt := range tests {
		if got := dispatchTargetsHost(tt.cmd); got != tt.want {
			t.Errorf("dispatchTargetsHost(%q) = %v, want %v", tt.cmd, got, tt.want)
		}
	}
}

// --host is gated in every dispatch_approval mode, "off" included.
func TestDispatchNeedsApproval_HostAlways(t *testing.T) {
	for _, mode := range []string{config.DispatchApprovalOff, config.DispatchApprovalNonReview, config.DispatchApprovalAll} {
		if !dispatchNeedsApproval("agentctl dispatch --host homelab --issue 4", mode) {
			t.Errorf("mode %s: --host not gated", mode)
		}
	}
	if dispatchNeedsApproval("agentctl dispatch --issue 4", config.DispatchApprovalOff) {
		t.Error("off gates a local dispatch")
	}
}

// runValidateBashHost runs ValidateBash under cfg with the host gate
// answering approved/decided and pin, and the local gate failing the test.
func runValidateBashHost(t *testing.T, cfg *config.Config, command string, approved bool, pin *hostPin) (hostCalled bool) {
	t.Helper()
	d := DefaultDeps()
	d.LoadConfig = func() *config.Config { return cfg }
	d.LoadProjectConfig = func(string) *config.ProjectConfig { return nil }
	SetDepsForTest(d)
	t.Cleanup(func() { SetDepsForTest(DefaultDeps()) })
	origLocal, origHost := dispatchGate, hostDispatchGate
	dispatchGate = func(_, _, _ string) (bool, bool, string) {
		t.Errorf("the local dispatch gate ran for %q", command)
		return false, false, ""
	}
	hostDispatchGate = func(_, _, _ string) (bool, bool, string, *hostPin) {
		hostCalled = true
		return approved, true, "", pin
	}
	t.Cleanup(func() { dispatchGate, hostDispatchGate = origLocal, origHost })
	stdin := `{"tool_name":"Bash","tool_input":{"command":` + strconv.Quote(command) + `}}`
	runHookCaptured(t, map[string]string{
		"AGENTCTL": "1", "AGENTCTL_AGENT_NAME": "lead", "AGENTCTL_WINDOW_ID": "w99",
		"AGENTCTL_SESSION_ID": "", "TMUX_PANE": "",
	}, stdin, ValidateBash)
	return hostCalled
}

type recordedPin struct {
	window string
	args   []string
	p      dispatchapproval.HostDispatch
}

func stubRecordHostPin(t *testing.T) *[]recordedPin {
	t.Helper()
	var got []recordedPin
	orig := recordHostPinFn
	recordHostPinFn = func(w string, args []string, p dispatchapproval.HostDispatch) error {
		got = append(got, recordedPin{w, args, p})
		return nil
	}
	t.Cleanup(func() { recordHostPinFn = orig })
	return &got
}

func TestValidateBash_HostGatedUnderOff(t *testing.T) {
	stubRecordApproval(t)
	pins := stubRecordHostPin(t)
	pin := &hostPin{args: []string{"--host", "homelab", "--issue", "4"}, payload: dispatchapproval.HostDispatch{Repo: "o/r"}}
	cfg := &config.Config{DispatchApproval: config.DispatchApprovalOff}
	if !runValidateBashHost(t, cfg, "agentctl dispatch --host homelab --issue 4", true, pin) {
		t.Fatal("the host gate did not run under dispatch_approval off")
	}
	if len(*pins) != 1 || (*pins)[0].window != "w99" || (*pins)[0].p.Source != hosts.ApprovalLaptop || (*pins)[0].p.Repo != "o/r" {
		t.Fatalf("pins = %+v", *pins)
	}
}

func TestValidateBash_HostDeniedRecordsNoPin(t *testing.T) {
	stubRecordApproval(t)
	pins := stubRecordHostPin(t)
	pin := &hostPin{args: []string{"--host", "homelab", "--issue", "4"}, payload: dispatchapproval.HostDispatch{Repo: "o/r"}}
	runValidateBashHost(t, &config.Config{}, "agentctl dispatch --host homelab --issue 4", false, pin)
	if len(*pins) != 0 {
		t.Fatalf("a denied popup recorded %+v", *pins)
	}
}

func TestHostDispatchDeny(t *testing.T) {
	stubHosts(t, clonedPlan, "homelab")
	tests := []struct {
		name, cmd, want string
	}{
		{"chained with another dispatch", "agentctl dispatch --host homelab --issue 4 && agentctl dispatch --issue 5", "only agentctl dispatch"},
		{"two host dispatches", "agentctl dispatch --host homelab --issue 4; agentctl dispatch --host homelab --issue 5", "only agentctl dispatch"},
		{"xargs wrapper", "echo 4 | xargs agentctl dispatch --host homelab --issue", "start the command with agentctl"},
		{"env wrapper", "env X=1 agentctl dispatch --host homelab --issue 4", "start the command with agentctl"},
		{"brace", "agentctl dispatch --host homelab --issue 4 --ag{ent,ent} x", "expanded by the shell"},
		{"glob", "agentctl dispatch --host homelab --issue 4 --agent x*", "expanded by the shell"},
		{"variable", "agentctl dispatch --host $H --issue 4", "expanded by the shell"},
		{"inside a script", "bash -c 'agentctl dispatch --host homelab --issue 4'", "not inside a script"},
		{"review", "agentctl dispatch --host homelab --review-pr 4", "--review-pr is not supported"},
		{"author", "agentctl dispatch --host homelab --issue 4 --author @3", "--author"},
		{"branch", "agentctl dispatch --host homelab --issue 4 --branch b", "--branch"},
		{"print prompt", "agentctl dispatch --host homelab --issue 4 --print-prompt=false", "--print-prompt"},
		{"unpaired host", "agentctl dispatch --host elsewhere --issue 4", "not a paired host"},
		{"bad host name", "agentctl dispatch --host Local --issue 4", "invalid host name"},
		{"no host value", "agentctl dispatch --issue 4 --host=", "invalid host name"},
		{"ok", "agentctl dispatch --host homelab --issue 4", ""},
		{"ok with print-prompt elsewhere", "agentctl dispatch --print-prompt -a x -p y && agentctl dispatch --host homelab --issue 4", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := hostDispatchDeny(tt.cmd)
			if tt.want == "" {
				if got != "" {
					t.Fatalf("denied: %s", got)
				}
				return
			}
			if !strings.Contains(got, tt.want) {
				t.Fatalf("deny = %q, want it to mention %q", got, tt.want)
			}
		})
	}
}

// Every deny of the host gate comes before any popup.
func TestHostDispatchPreviewGate_Denies(t *testing.T) {
	t.Setenv("TMUX", "/tmp/fake-tmux-socket")
	stubHosts(t, clonedPlan, "homelab")
	failIfDispatchPopupRunnerCalled(t)
	stubTicketSpec(t)
	tests := []struct {
		name, cmd, want string
	}{
		{"prompt key not found", "agentctl dispatch --host homelab -a x --prompt-key missing-key", "key not found"},
		{"prompt key set in the same line is not literal", `agentctl context set k "$X" && agentctl dispatch --host homelab -a x -k k`, "key not found"},
		{"cd first", "cd /elsewhere && agentctl dispatch --host homelab --issue 4", "changes directory"},
		{"bad repo", "agentctl dispatch --host homelab --issue 4 --repo nope", "invalid --repo"},
		{"chained dispatch", "agentctl dispatch --host homelab --issue 4 && agentctl dispatch --issue 5", "only agentctl dispatch"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, decided, deny, pin := hostDispatchPreviewGate("orch", tt.cmd, t.TempDir())
			if decided || !strings.Contains(deny, tt.want) || pin != nil {
				t.Fatalf("got decided=%v deny=%q pin=%v, want a deny mentioning %q", decided, deny, pin, tt.want)
			}
		})
	}
}

func TestHostDispatchPreviewGate_NotAGitHubCheckout(t *testing.T) {
	t.Setenv("TMUX", "/tmp/fake-tmux-socket")
	stubHosts(t, clonedPlan, "homelab")
	hostRepoOf = func(string) string { return "" }
	failIfDispatchPopupRunnerCalled(t)
	_, _, deny, _ := hostDispatchPreviewGate("orch", "agentctl dispatch --host homelab --issue 4", t.TempDir())
	if !strings.Contains(deny, "needs a GitHub repo") || !strings.Contains(deny, "--repo") {
		t.Fatalf("deny = %q", deny)
	}
}

func TestHostDispatchPreviewGate_AdhocPromptKey(t *testing.T) {
	t.Setenv("TMUX", "/tmp/fake-tmux-socket")
	t.Setenv("AGENTCTL_SESSION_ID", "sess-host-adhoc")
	reqs := stubHosts(t, clonedPlan, "homelab")
	setContextKey(t, "brief", "Do the remote thing.")
	command := "agentctl dispatch --host homelab --agent go-engineer --prompt-key brief --model opus"
	removeDispatchLockForTest(t, command)
	var args DispatchPreviewArgs
	withFakeDispatchPopupRunner(t, func(_, _ int, argsFile string) error {
		args = readPopupArgs(t, argsFile)
		return nil
	})
	approved, decided, deny, pin := hostDispatchPreviewGate("orch", command, t.TempDir())
	if !approved || !decided || deny != "" {
		t.Fatalf("got (%v, %v, %q)", approved, decided, deny)
	}
	if len(*reqs) != 1 || (*reqs)[0].Repo != "o/r" || (*reqs)[0].Mode != hosts.DispatchModeAdhoc ||
		(*reqs)[0].Prompt != "Do the remote thing." || (*reqs)[0].Model != "opus" {
		t.Fatalf("plan requests = %+v", *reqs)
	}
	d := args.Details
	if d.Host != "homelab" || d.Project != "r" || d.Unavailable != "" || d.AskingProject != "" || d.OtherProject {
		t.Errorf("details = %+v", d)
	}
	if args.Prompt != "Do the remote thing." || args.TargetAgent != "go-engineer" {
		t.Errorf("args = %+v", args)
	}
	want := []string{"--host", "homelab", "--agent", "go-engineer", "--prompt-key", "brief", "--model", "opus"}
	if pin == nil || !slices.Equal(pin.args, want) {
		t.Fatalf("pin = %+v", pin)
	}
	if p := pin.payload; p.Repo != "o/r" || p.Agent != "go-engineer" || p.Model != "opus" || p.Prompt != "Do the remote thing." || p.Spec != nil {
		t.Errorf("payload = %+v", p)
	}
}

// A `context set` chained before the dispatch is what the key will hold:
// the popup and the pin carry it.
func TestHostDispatchPreviewGate_InlineContextSet(t *testing.T) {
	t.Setenv("TMUX", "/tmp/fake-tmux-socket")
	t.Setenv("AGENTCTL_SESSION_ID", "sess-host-inline")
	stubHosts(t, clonedPlan, "homelab")
	stubTicketSpec(t)
	command := "agentctl context set k 'inline brief' && agentctl dispatch --host homelab -a x -k k"
	removeDispatchLockForTest(t, command)
	withFakeDispatchPopupRunner(t, func(int, int, string) error { return nil })
	_, decided, deny, pin := hostDispatchPreviewGate("orch", command, t.TempDir())
	if !decided || deny != "" || pin == nil || pin.payload.Prompt != "inline brief" {
		t.Fatalf("decided=%v deny=%q pin=%+v", decided, deny, pin)
	}
	if !slices.Equal(pin.args, []string{"--host", "homelab", "-a", "x", "-k", "k"}) {
		t.Errorf("pin args = %q", pin.args)
	}
}

func TestHostDispatchPreviewGate_IssueSpecAndLabels(t *testing.T) {
	t.Setenv("TMUX", "/tmp/fake-tmux-socket")
	t.Setenv("AGENTCTL_SESSION_ID", "sess-host-issue")
	reqs := stubHosts(t, clonedPlan, "homelab")
	key := ctxstore.TicketSpecKey("o/r", 42)
	stubTicketSpec(t, ctxstore.Entry{Key: key, Content: "the spec"})
	stubGhIssue(t, func(context.Context) ([]byte, error) {
		return issueJSON(t, "Remote work", "Body.", "OPEN", "go"), nil
	})
	command := "agentctl dispatch --host homelab --issue 42"
	removeDispatchLockForTest(t, command)
	var args DispatchPreviewArgs
	withFakeDispatchPopupRunner(t, func(_, _ int, argsFile string) error {
		args = readPopupArgs(t, argsFile)
		return nil
	})
	_, decided, deny, pin := hostDispatchPreviewGate("orch", command, t.TempDir())
	if !decided || deny != "" {
		t.Fatalf("decided=%v deny=%q", decided, deny)
	}
	// The labels pick the agent here, and the host is asked for that one.
	if len(*reqs) != 1 || (*reqs)[0].Agent != "go-engineer" || (*reqs)[0].Issue != 42 || (*reqs)[0].Prompt != "" {
		t.Fatalf("plan requests = %+v", *reqs)
	}
	if args.Details.Issue == nil || args.Details.Issue.Title != "Remote work" || args.Details.Issue.SpecKey != key {
		t.Errorf("issue = %+v", args.Details.Issue)
	}
	if !strings.Contains(args.Prompt, "the spec") {
		t.Errorf("prompt = %q", args.Prompt)
	}
	if pin == nil || pin.payload.Spec == nil || pin.payload.Spec.Content != "the spec" || pin.payload.Agent != "go-engineer" || pin.payload.Prompt != "" {
		t.Fatalf("pin = %+v", pin)
	}
}

// The host's plan failing never denies: the popup asks, naming why the
// plan is missing.
func TestHostDispatchPreviewGate_PlanFailureStillAsks(t *testing.T) {
	tests := []struct {
		name string
		plan func(hosts.DispatchRequest) (hosts.DispatchPlan, error)
		want string
	}{
		{"unreachable", func(hosts.DispatchRequest) (hosts.DispatchPlan, error) {
			return hosts.DispatchPlan{}, context.DeadlineExceeded
		}, "homelab unreachable"},
		{"refused", func(hosts.DispatchRequest) (hosts.DispatchPlan, error) {
			return hosts.DispatchPlan{}, &hosts.APIError{Status: 403, Code: "forbidden", Message: "scope"}
		}, "homelab: scope"},
		{"no scope", func(hosts.DispatchRequest) (hosts.DispatchPlan, error) {
			return hosts.DispatchPlan{}, hosts.ErrNoDispatchScope
		}, "dispatch scope"},
		{"not cloned", func(hosts.DispatchRequest) (hosts.DispatchPlan, error) {
			return hosts.DispatchPlan{Details: remoteapproval.Details{Agent: "x"}}, nil
		}, "homelab has no clone of o/r"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TMUX", "/tmp/fake-tmux-socket")
			t.Setenv("AGENTCTL_SESSION_ID", "sess-host-fail-"+tt.name)
			stubHosts(t, tt.plan, "homelab")
			command := "agentctl dispatch --host homelab -a x -p hello"
			removeDispatchLockForTest(t, command)
			var args DispatchPreviewArgs
			called := withFakeDispatchPopupRunner(t, func(_, _ int, argsFile string) error {
				args = readPopupArgs(t, argsFile)
				return nil
			})
			_, decided, deny, pin := hostDispatchPreviewGate("orch", command, t.TempDir())
			if !*called || !decided || deny != "" || pin == nil {
				t.Fatalf("called=%v decided=%v deny=%q pin=%v", *called, decided, deny, pin)
			}
			d := args.Details
			if d.Host != "homelab" || !strings.Contains(d.Unavailable, tt.want) || d.Agent != "x" || d.Mode != "ad-hoc" {
				t.Errorf("details = %+v, want unavailable %q", d, tt.want)
			}
		})
	}
}

// Without tmux no popup can be shown: the gate stays silent and records
// nothing, so the CLI refuses the launch from an agent session.
func TestHostDispatchPreviewGate_NoTmuxPassesThrough(t *testing.T) {
	t.Setenv("TMUX", "")
	stubHosts(t, clonedPlan, "homelab")
	failIfDispatchPopupRunnerCalled(t)
	approved, decided, deny, pin := hostDispatchPreviewGate("orch", "agentctl dispatch --host homelab -a x -p hi", t.TempDir())
	if approved || decided || deny != "" || pin != nil {
		t.Fatalf("got (%v, %v, %q, %v)", approved, decided, deny, pin)
	}
}

func TestParseHostFlags_NoWorktreeValue(t *testing.T) {
	tests := []struct {
		cmd  string
		want bool
	}{
		{"agentctl dispatch --host h --issue 4 --no-worktree", true},
		{"agentctl dispatch --host h --issue 4 --no-worktree=true", true},
		{"agentctl dispatch --host h --issue 4 --no-worktree=false", false},
		{"agentctl dispatch --host h --issue 4 --no-worktree --no-worktree=false", false},
		{"agentctl dispatch --host h --issue 4 --no-worktree --no-worktree=bogus", true},
		{"agentctl dispatch --host h --issue 4", false},
		{"agentctl dispatch --host h --issue 4 --no-worktree=yes", true},
		{"agentctl dispatch --host h --issue 4 --no-worktree=True", true},
		{"agentctl dispatch --host h --issue 4 --no-worktree --no-worktree=NO", false},
		// Kong rejects t/f (strconv.ParseBool would not), so no change.
		{"agentctl dispatch --host h --issue 4 --no-worktree=t", false},
		{"agentctl dispatch --host h --issue 4 --no-worktree --no-worktree=f", true},
	}
	for _, tt := range tests {
		if got := parseHostFlags(gatedDispatchSegment(tt.cmd)).noWorktree; got != tt.want {
			t.Errorf("%q: noWorktree = %v, want %v", tt.cmd, got, tt.want)
		}
	}
}
