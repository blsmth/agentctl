package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/remoteapproval"
	"github.com/blsmth/agentctl/internal/serve/hostwatch"
	"github.com/blsmth/agentctl/internal/tmux"
)

const noticeLine = "[agentctl] homelab:@12 go-engineer (issue #42) is done. agentctl status peek homelab:@12"

func TestDeliverRemoteNotice(t *testing.T) {
	for _, tc := range []struct {
		name          string
		state, pane   string
		window, sess  string
		injected      bool
		undeliverable bool
	}{
		{"idle parent", "idle", idlePane, "@523", "parent-sess", true, false},
		{"working parent queues", "working", workingPane, "@523", "parent-sess", true, false},
		{"dialog open: retried later", "blocked", dialogPane, "@523", "parent-sess", false, false},
		{"parent runs another session", "idle", idlePane, "@523", "old-sess", false, true},
		{"parent gone", "idle", idlePane, "@999", "parent-sess", false, true},
		{"no session recorded", "idle", idlePane, "@523", "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newWriteEnv(t, false) // notices do not depend on serve.allow_write
			g := writeGroup(tc.state, false, "lead", "bare")
			g.Rows[0].SessionID = "parent-sess"
			e.fleet.set(g)
			e.panes.set(tc.pane)
			err := e.deliverRemoteNotice(tc.window, tc.sess, noticeLine)
			if got := err == nil; got != tc.injected {
				t.Fatalf("err = %v", err)
			}
			if got := errors.Is(err, hostwatch.ErrNoticeUndeliverable); got != tc.undeliverable {
				t.Fatalf("undeliverable = %v (err %v)", got, err)
			}
			if tc.injected {
				if len(e.inj.got) != 1 || e.inj.got[0] != noticeLine {
					t.Fatalf("injected %q", e.inj.got)
				}
			} else if len(e.inj.got) != 0 {
				t.Fatalf("injected %q", e.inj.got)
			}
			if tc.window == "@523" && tc.sess != "" {
				var final *auditEntry
				for _, l := range e.auditLines(t) {
					if l.Action == "remote_notice" && l.Result != auditAttemptResult {
						final = &l
					}
				}
				if final == nil || final.Window != "@523" || (final.Result == "ok") != tc.injected {
					t.Errorf("audit = %+v", e.auditLines(t))
				}
			}
		})
	}
}

// A notice the inject path typed but could not confirm submitted counts as
// delivered (hostwatch records it and never types it again); a refusal
// before anything was typed stays a retryable error.
func TestDeliverRemoteNoticeUnconfirmed(t *testing.T) {
	for _, tc := range []struct {
		name       string
		injErr     error
		wantErr    bool
		wantResult string
	}{
		{"typed, still staged after the retries", fmt.Errorf("pane %%1: %w", fmt.Errorf("%w: content still staged", tmux.ErrUnconfirmed)), false, auditUnconfirmed},
		{"typed, dialog after Enter", fmt.Errorf("%w: %w", tmux.ErrUnconfirmed, tmux.ErrDialogBlocking), false, auditUnconfirmed},
		{"dialog before typing", fmt.Errorf("send content: %w", tmux.ErrDialogBlocking), true, codeNotIdle},
		{"pane unreadable before typing", fmt.Errorf("send content: %w", tmux.ErrCannotVerify), true, codeActionFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newWriteEnv(t, false)
			g := writeGroup("working", false, "lead", "bare")
			g.Rows[0].SessionID = "parent-sess"
			e.fleet.set(g)
			e.panes.set(workingPane)
			e.inj.err = tc.injErr
			err := e.deliverRemoteNotice("@523", "parent-sess", noticeLine)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error %v", err, tc.wantErr)
			}
			if errors.Is(err, hostwatch.ErrNoticeUndeliverable) {
				t.Fatalf("err = %v: a retryable refusal reported undeliverable", err)
			}
			lines := e.auditLines(t)
			if len(lines) == 0 || lines[len(lines)-1].Action != "remote_notice" || lines[len(lines)-1].Result != tc.wantResult {
				t.Errorf("audit = %+v, want final result %q", lines, tc.wantResult)
			}
		})
	}
}

func TestControllerPresenceRoute(t *testing.T) {
	ts := newTestServer(t, config.ServeConfig{})
	_, phone := ts.pairDevice(t, "phone")
	_, ctl := ts.pairController(t, "laptop", hosts.ScopeRead)
	h := ts.Handler()
	if w := send(h, "POST", hosts.PresencePath, `{"laptop_active":true}`, withCookie(phone)); w.Code != http.StatusForbidden {
		t.Fatalf("phone: status %d", w.Code)
	}
	if ts.controllers.Any() {
		t.Fatal("a phone report counted")
	}
	if w := send(h, "POST", hosts.PresencePath, `{}`, withBearer(ctl)); w.Code != http.StatusBadRequest {
		t.Fatalf("empty body: status %d", w.Code)
	}
	if w := send(h, "POST", hosts.PresencePath, `{"laptop_active":true}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("no credential: status %d", w.Code)
	}
	if w := send(h, "POST", hosts.PresencePath, `{"laptop_active":true}`, withBearer(ctl)); w.Code != http.StatusOK {
		t.Fatalf("controller: status %d %s", w.Code, w.Body)
	}
	if !ts.controllers.Any() {
		t.Fatal("controller report not recorded")
	}
	ts.clock.Advance(presenceTTL)
	if ts.controllers.Any() {
		t.Fatal("a report older than presenceTTL still counts")
	}
	send(h, "POST", hosts.PresencePath, `{"laptop_active":true}`, withBearer(ctl))
	send(h, "POST", hosts.PresencePath, `{"laptop_active":false}`, withBearer(ctl))
	if ts.controllers.Any() {
		t.Fatal("an inactive report kept the controller active")
	}
}

func TestWithControllerPresence(t *testing.T) {
	localErr := errors.New("no laptop signal")
	for _, tc := range []struct {
		name       string
		controller bool
		local      time.Duration
		err        error
		wantIdle   time.Duration
		wantErr    bool
	}{
		{"controller active, headless host", true, 0, localErr, 0, false},
		{"controller active, idle host", true, time.Hour, nil, 0, false},
		{"controller away: the host's own probe", false, time.Hour, nil, time.Hour, false},
		{"controller away, headless host", false, 0, localErr, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := withControllerPresence(func(context.Context) (time.Duration, error) { return tc.local, tc.err },
				func() bool { return tc.controller })
			idle, err := probe(t.Context())
			if idle != tc.wantIdle || (err != nil) != tc.wantErr {
				t.Fatalf("probe = %v, %v", idle, err)
			}
		})
	}
}

// The host's approval JSON is what the laptop hashes: an approval serve
// shows decodes into hosts.Approval with a matching payload hash, so a
// controller of the same build never sees "build skew".
func TestApprovalViewMatchesHostsApproval(t *testing.T) {
	req := remoteapproval.Request{
		ID: strings.Repeat("ab", 16), Kind: remoteapproval.KindDispatch, AskingAgent: "lead", Session: "agentctl-proj",
		WindowID: "@4", TargetAgent: "go-engineer", Issue: 7, Prompt: "p", Command: "agentctl dispatch --issue 7",
		Details:  remoteapproval.Details{Project: "proj", Issue: &remoteapproval.IssueInfo{Title: "t", Labels: []string{"bug"}}},
		Deadline: time.Now().Add(time.Minute),
	}
	p := &pendingApproval{req: req, hash: remoteapproval.PayloadHash(req), opened: time.Now(), deadline: req.Deadline}
	b, err := json.Marshal(p.view(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	var a hosts.Approval
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	if !a.PayloadOK() {
		t.Fatalf("hash mismatch for %s", b)
	}
}
