package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/hooks"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/remoteapproval"
)

// fakeApprovalHost is a host serving one approval.
type fakeApprovalHost struct {
	a        hosts.Approval
	fetchErr error
	postErr  error
	posts    []string
}

func (f *fakeApprovalHost) Approval(_ context.Context, id string) (hosts.Approval, error) {
	if f.fetchErr != nil {
		return hosts.Approval{}, f.fetchErr
	}
	if id != f.a.ID {
		return hosts.Approval{}, hosts.ErrApprovalNotPending
	}
	return f.a, nil
}

func (f *fakeApprovalHost) AnswerApproval(_ context.Context, id, decision, hash string) error {
	f.posts = append(f.posts, id+":"+decision+":"+hash)
	return f.postErr
}

func hostApproval() hosts.Approval {
	a := hosts.Approval{
		ID: strings.Repeat("ab", 16), Kind: remoteapproval.KindDispatch, AskingAgent: "lead\x1b]0;x\x07", Session: "agentctl-proj",
		WindowID: "@4", TargetAgent: "go-engineer", Issue: 7, Prompt: "line one\nline two \x1b[2J", Command: "agentctl dispatch --issue 7",
		Details:  remoteapproval.Details{Project: "proj", Mode: "issue #7", Dir: "~/code/proj\x1b[1A"},
		Deadline: time.Now().Add(time.Minute).UTC().Format(time.RFC3339),
	}
	a.PayloadSHA256 = a.Hash()
	return a
}

// popupStub answers the popup and records what it showed.
type popupStub struct {
	approved, decided bool
	shown             []hooks.DispatchPreviewArgs
}

func (p *popupStub) show(_ context.Context, args hooks.DispatchPreviewArgs, _ time.Time) (bool, bool) {
	p.shown = append(p.shown, args)
	return p.approved, p.decided
}

func stubHostApproval(t *testing.T, host *fakeApprovalHost, popup *popupStub) {
	t.Helper()
	prevClient, prevPopup := hostApprovalClientFn, showApprovalPopupFn
	t.Cleanup(func() { hostApprovalClientFn, showApprovalPopupFn = prevClient, prevPopup })
	hostApprovalClientFn = func(name string) (hostApprovalClient, error) {
		if name != "homelab" {
			return nil, fmt.Errorf("no host %s", name)
		}
		return host, nil
	}
	showApprovalPopupFn = popup.show
}

func TestRunHostApprovalPopup(t *testing.T) {
	a := hostApproval()
	skew := a
	skew.Prompt = "something else"
	for _, tc := range []struct {
		name      string
		host      fakeApprovalHost
		popup     popupStub
		wantShown bool
		wantPosts []string
		wantErr   bool
	}{
		{"allow", fakeApprovalHost{a: a}, popupStub{approved: true, decided: true}, true, []string{a.ID + ":allow:" + a.PayloadSHA256}, false},
		{"deny", fakeApprovalHost{a: a}, popupStub{decided: true}, true, []string{a.ID + ":deny:" + a.PayloadSHA256}, false},
		{"no answer posts nothing", fakeApprovalHost{a: a}, popupStub{}, true, nil, false},
		{"hash mismatch shows nothing", fakeApprovalHost{a: skew}, popupStub{approved: true, decided: true}, false, nil, false},
		{"already answered on the phone", fakeApprovalHost{fetchErr: hosts.ErrApprovalNotPending}, popupStub{approved: true, decided: true}, false, nil, false},
		{"answered elsewhere meanwhile (409)", fakeApprovalHost{a: a, postErr: fmt.Errorf("%w: 409", hosts.ErrApprovalNotPending)}, popupStub{approved: true, decided: true}, true, []string{a.ID + ":allow:" + a.PayloadSHA256}, false},
		{"host error", fakeApprovalHost{fetchErr: errors.New("unreachable")}, popupStub{approved: true, decided: true}, false, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubHostApproval(t, &tc.host, &tc.popup)
			err := runHostApprovalPopup(t.Context(), "homelab", a.ID)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
			if got := len(tc.popup.shown) > 0; got != tc.wantShown {
				t.Fatalf("shown = %v, want %v", got, tc.wantShown)
			}
			if strings.Join(tc.host.posts, ",") != strings.Join(tc.wantPosts, ",") {
				t.Fatalf("posts = %v, want %v", tc.host.posts, tc.wantPosts)
			}
		})
	}
}

// A popup cancelled because the host resolved the approval (SIGTERM) posts
// nothing, even if the stub claims a decision.
func TestRunHostApprovalPopupCancelled(t *testing.T) {
	host := &fakeApprovalHost{a: hostApproval()}
	popup := &popupStub{approved: true, decided: true}
	stubHostApproval(t, host, popup)
	ctx, cancel := context.WithCancel(t.Context())
	showApprovalPopupFn = func(c context.Context, args hooks.DispatchPreviewArgs, d time.Time) (bool, bool) {
		cancel()
		return popup.show(c, args, d)
	}
	if err := runHostApprovalPopup(ctx, "homelab", host.a.ID); err != nil {
		t.Fatal(err)
	}
	if len(host.posts) != 0 {
		t.Fatalf("posted %v after cancel", host.posts)
	}
}

func TestHostApprovalArgs(t *testing.T) {
	a := hostApproval()
	args := hostApprovalArgs("homelab", a)
	if args.Kind != hooks.PreviewKindDispatch || args.Details.Host != "homelab" {
		t.Fatalf("args = %+v", args)
	}
	if args.AgentName != "lead (homelab:@4)" {
		t.Errorf("AgentName = %q", args.AgentName)
	}
	if args.Prompt != "line one\nline two " || args.Details.Dir != "~/code/proj" {
		t.Errorf("host text not cleaned: prompt %q dir %q", args.Prompt, args.Details.Dir)
	}

	b := a
	b.Kind, b.Command = remoteapproval.KindBash, "make deploy\x1b[0m"
	if args := hostApprovalArgs("homelab", b); args.Kind != hooks.PreviewKindBash || args.Command != "make deploy" || args.Details.Project != "" {
		t.Errorf("bash args = %+v", args)
	}
	tm := a
	tm.Kind, tm.Details = remoteapproval.KindTemplate, remoteapproval.Details{Template: "triage", Mode: "edit template"}
	if args := hostApprovalArgs("homelab", tm); args.Kind != hooks.PreviewKindTemplate || args.TemplateName != "triage" || args.TemplateAction != "edit" {
		t.Errorf("template args = %+v", args)
	}
	c := a
	c.Kind = remoteapproval.KindCron
	if args := hostApprovalArgs("homelab", c); args.Kind != hooks.PreviewKindCron {
		t.Errorf("cron args = %+v", args)
	}
}

func TestRunHostApprovalPopupRefusesAgents(t *testing.T) {
	prev := hostCallerIsAgent
	t.Cleanup(func() { hostCallerIsAgent = prev })
	hostCallerIsAgent = func() bool { return true }
	if err := RunHostApprovalPopup("homelab", strings.Repeat("ab", 16)); err == nil {
		t.Fatal("an agent session ran host-approval-popup")
	}
}
