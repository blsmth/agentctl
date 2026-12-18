package hosts

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

func TestDispatchPlanAndDispatch(t *testing.T) {
	var gotPlan, gotDispatch DispatchRequest
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/remote/dispatch/plan", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get(csrfHeader) != "1" {
			http.Error(w, "auth", http.StatusUnauthorized)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&gotPlan)
		_, _ = w.Write([]byte(`{"project":"agentctl\u001b[31m","agent":"go-engineer","resolved_dir":"/home/b/code/agentctl","repo_cloned":true}`))
	})
	mux.HandleFunc("POST /v1/remote/dispatch", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotDispatch)
		_, _ = w.Write([]byte(`{"result":{"window":"@12"},"host_session":"agentctl-x","window_id":"@12","session_id":"s-1"}`))
	})
	c := actionClient(t, []string{ScopeRead, ScopeDispatch}, mux)
	req := DispatchRequest{Repo: "o/r", Mode: DispatchModeIssue, Issue: 42, Approval: DispatchApproval{Source: ApprovalLaptop}}

	plan, err := c.DispatchPlan(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Project != "agentctl" || !plan.RepoCloned || plan.Agent != "go-engineer" {
		t.Errorf("plan = %+v (control bytes must be cleaned)", plan)
	}
	if gotPlan.Repo != "o/r" || gotPlan.Issue != 42 {
		t.Errorf("plan request = %+v", gotPlan)
	}

	res, err := c.Dispatch(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.WindowID != "@12" || res.HostSession != "agentctl-x" || res.SessionID != "s-1" {
		t.Errorf("result = %+v", res)
	}
	if gotDispatch.Approval.Source != ApprovalLaptop {
		t.Errorf("dispatch request = %+v", gotDispatch)
	}
}

func TestDispatchNeedsScope(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { t.Error("a call was made without the dispatch scope") })
	c := actionClient(t, []string{ScopeRead, ScopeAct}, mux)
	if _, err := c.DispatchPlan(context.Background(), DispatchRequest{}); !errors.Is(err, ErrNoDispatchScope) {
		t.Errorf("plan err = %v", err)
	}
	if _, err := c.Dispatch(context.Background(), DispatchRequest{}); !errors.Is(err, ErrNoDispatchScope) {
		t.Errorf("dispatch err = %v", err)
	}
}

func TestDispatchRefusesBadWindowID(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/remote/dispatch", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"result":{},"window_id":"@1;rm"}`))
	})
	c := actionClient(t, []string{ScopeDispatch}, mux)
	if _, err := c.Dispatch(context.Background(), DispatchRequest{}); err == nil {
		t.Fatal("a malformed window ID was accepted")
	}
}

func TestWindowNotFound(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/sessions/s/windows/12", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"no such window","code":"not_found"}`))
	})
	mux.HandleFunc("GET /v1/sessions/s/windows/13", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"window_id":"@13","done":true}`))
	})
	c := actionClient(t, []string{ScopeRead}, mux)
	if _, err := c.Window(context.Background(), "s", "@12"); !IsNotFound(err) {
		t.Errorf("err = %v, want not found", err)
	}
	w, err := c.Window(context.Background(), "s", "@13")
	if err != nil || !w.Done {
		t.Errorf("window = %+v, %v", w, err)
	}
}
