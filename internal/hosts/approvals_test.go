package hosts

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/remoteapproval"
)

func testApproval() Approval {
	a := Approval{
		ID: strings.Repeat("ab", 16), Kind: remoteapproval.KindDispatch, AskingAgent: "lead", Session: "agentctl-proj",
		WindowID: "@4", TargetAgent: "go-engineer", Issue: 7, Prompt: "do it", Command: "agentctl dispatch --issue 7",
		Details:  remoteapproval.Details{Project: "proj", Mode: "issue #7"},
		Deadline: "2026-12-18T12:00:00Z",
	}
	a.PayloadSHA256 = a.Hash()
	return a
}

func TestApprovalPayloadOK(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Approval)
		ok   bool
	}{
		{"as sent", func(*Approval) {}, true},
		{"prompt differs from the hash", func(a *Approval) { a.Prompt += " and push to main" }, false},
		{"details differ", func(a *Approval) { a.Details.Dir = "/elsewhere" }, false},
		{"no hash", func(a *Approval) { a.PayloadSHA256 = "" }, false},
		{"bad id", func(a *Approval) { a.ID = "x"; a.PayloadSHA256 = a.Hash() }, false},
		{"deadline is not hashed", func(a *Approval) { a.Deadline = "2030-01-01T00:00:00Z" }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApproval()
			tc.edit(&a)
			if got := a.PayloadOK(); got != tc.ok {
				t.Fatalf("PayloadOK = %v, want %v", got, tc.ok)
			}
		})
	}
	if got := testApproval().DeadlineTime(); !got.Equal(time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("DeadlineTime = %v", got)
	}
}

func TestClientApprovalCalls(t *testing.T) {
	a := testApproval()
	var rec recorded
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/approvals/{id}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("id") {
		case a.ID:
			_ = json.NewEncoder(w).Encode(struct {
				Approval
				Status string `json:"status"`
			}{a, "pending"})
		case strings.Repeat("cd", 16):
			_, _ = w.Write([]byte(`{"id":"` + strings.Repeat("cd", 16) + `","status":"resolved","outcome":"approved"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"no such approval","code":"not_found"}`))
		}
	})
	mux.HandleFunc("POST /v1/approvals/{id}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Decision      string `json:"decision"`
			PayloadSHA256 string `json:"payload_sha256"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		rec.add(r.PathValue("id") + ":" + body.Decision + ":" + body.PayloadSHA256)
		if r.PathValue("id") != a.ID {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"the approval is no longer pending","code":"already_answered"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("POST "+PresencePath, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		b, _ := json.Marshal(body)
		rec.add("presence:" + string(b))
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	c := actionClient(t, []string{ScopeRead, ScopeApprove}, mux)
	ctx := t.Context()

	got, err := c.Approval(ctx, a.ID)
	if err != nil || !got.PayloadOK() || got.Prompt != a.Prompt {
		t.Fatalf("Approval = %+v, %v", got, err)
	}
	if _, err := c.Approval(ctx, strings.Repeat("cd", 16)); !errors.Is(err, ErrApprovalNotPending) {
		t.Errorf("resolved approval: err = %v", err)
	}
	if _, err := c.Approval(ctx, strings.Repeat("ef", 16)); !errors.Is(err, ErrApprovalNotPending) {
		t.Errorf("unknown approval: err = %v", err)
	}
	if _, err := c.Approval(ctx, "../../v1/fleet"); err == nil {
		t.Error("an invalid id was fetched")
	}

	if err := c.AnswerApproval(ctx, a.ID, remoteapproval.Allow, a.PayloadSHA256); err != nil {
		t.Fatal(err)
	}
	if err := c.AnswerApproval(ctx, strings.Repeat("cd", 16), remoteapproval.Deny, "h"); !errors.Is(err, ErrApprovalNotPending) {
		t.Errorf("409: err = %v", err)
	}
	if err := c.AnswerApproval(ctx, a.ID, "maybe", "h"); err == nil {
		t.Error("an invalid decision was sent")
	}
	if err := c.ReportPresence(ctx, true); err != nil {
		t.Fatal(err)
	}
	want := []string{
		a.ID + ":allow:" + a.PayloadSHA256,
		strings.Repeat("cd", 16) + ":deny:h",
		`presence:{"laptop_active":true}`,
	}
	if g := rec.all(); strings.Join(g, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v\nwant %v", g, want)
	}
}

func TestNoticesLedger(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	n, err := LoadNotices(dir, "homelab")
	if err != nil {
		t.Fatal(err)
	}
	k := NoticeKey{Window: "@12", SessionID: "a3f9", StateSince: "2026-12-18T11:00:00Z"}
	old := NoticeKey{Window: "@1", SessionID: "b", StateSince: "x"}
	if n.Delivered(k) {
		t.Fatal("empty ledger has k")
	}
	if err := n.Record(old, now.Add(-8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := n.Record(k, now); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(NoticesPath(dir, "homelab"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("ledger mode: %v %v", fi, err)
	}
	again, err := LoadNotices(dir, "homelab")
	if err != nil {
		t.Fatal(err)
	}
	if !again.Delivered(k) {
		t.Error("ledger lost k across a reload")
	}
	if again.Delivered(old) {
		t.Error("an entry older than the TTL was kept")
	}
	other := k
	other.StateSince = "2026-12-18T11:30:00Z"
	if again.Delivered(other) {
		t.Error("a new state spell counts as delivered")
	}
	if _, err := LoadNotices(dir, "../x"); err == nil {
		t.Error("an invalid host name was accepted")
	}
}
