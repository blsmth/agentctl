package hosts

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestClientForward: Forward sends the controller's credential, the CSRF
// header and on-behalf-of, passes the body through and returns the host's
// status and body whatever the status.
func TestClientForward(t *testing.T) {
	var got struct {
		auth, csrf, who, body, uri string
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.auth, got.csrf, got.who, got.body, got.uri = r.Header.Get("Authorization"), r.Header.Get("X-Agentctl-CSRF"), r.Header.Get(OnBehalfOfHeader), string(b), r.URL.RequestURI()
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":"busy","code":"not_idle"}`)
	})
	c := actionClient(t, []string{ScopeRead, ScopeAct}, mux)
	status, body, err := c.Forward(t.Context(), http.MethodPost, WindowPath("agentctl-x", "@3", "/reply"), "phone", []byte(`{"text":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	if status != http.StatusConflict || string(body) != `{"error":"busy","code":"not_idle"}` {
		t.Errorf("status %d body %s", status, body)
	}
	if got.auth != "Bearer tok" || got.csrf != "1" || got.who != "phone" || got.body != `{"text":"hi"}` || got.uri != "/v1/sessions/agentctl-x/windows/3/reply" {
		t.Errorf("host saw %+v", got)
	}
	// No on-behalf-of: no header.
	if _, _, err := c.Forward(t.Context(), http.MethodGet, "/v1/fleet", "", nil); err != nil || got.who != "" {
		t.Errorf("err %v, on-behalf-of %q", err, got.who)
	}
	// An absolute URL never leaves the paired host.
	if _, _, err := c.Forward(t.Context(), http.MethodGet, "https://example.com/x", "", nil); err == nil {
		t.Error("absolute URL accepted")
	}
}

func TestClientForwardTooLarge(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", maxResponseBytes+1))
	})
	c := actionClient(t, []string{ScopeRead}, mux)
	if _, _, err := c.Forward(t.Context(), http.MethodGet, "/v1/fleet", "", nil); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("err = %v", err)
	}
}

// DialTerminalAs names the person on the handshake.
func TestDialTerminalAs(t *testing.T) {
	who := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/sessions/{s}/windows/{w}/terminal", func(w http.ResponseWriter, r *http.Request) {
		who <- r.Header.Get(OnBehalfOfHeader)
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_ = c.Close(websocket.StatusNormalClosure, "")
	})
	c := actionClient(t, []string{ScopeRead}, mux)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, err := c.DialTerminalAs(ctx, "agentctl-x", "@3", "phone")
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.CloseNow()
	if got := <-who; got != "phone" {
		t.Errorf("on-behalf-of = %q", got)
	}
}

// TestCachedViews: Cached reads every host's cache without fetching, cleans
// it, drops invalid window IDs and stamps the host on each window.
func TestCachedViews(t *testing.T) {
	f := newFakeMerger(t)
	testRecord(t, f.Store, "homelab")
	testRecord(t, f.Store, "nas")
	g := oneGroup("working")
	g[0].Key = "/home/me/code/proj"
	g[0].Windows[0].Recap = "fix \x1b[2Jthe bug"
	g[0].Windows = append(g[0].Windows, g[0].Windows[0])
	g[0].Windows[1].WindowID = "@x;rm"
	if err := WriteCache(f.StateDir, "homelab", FleetCache{FetchedAt: t0, Connected: true, Groups: g}); err != nil {
		t.Fatal(err)
	}
	f.now = t0.Add(time.Second)
	views := f.Cached()
	if f.fetches.Load() != 0 {
		t.Fatalf("Cached fetched %d times", f.fetches.Load())
	}
	if len(views) != 2 || views[0].Host.Name != "homelab" || views[1].Host.Name != "nas" {
		t.Fatalf("views = %+v", views)
	}
	v := views[0]
	if v.State != nil || len(v.Groups) != 1 || v.Groups[0].Key != "/home/me/code/proj" {
		t.Fatalf("homelab view %+v", v)
	}
	ws := v.Groups[0].Windows
	if len(ws) != 1 || ws[0].Host != "homelab" || ws[0].Recap != "fix the bug" {
		t.Errorf("windows %+v", ws)
	}
	if views[1].State == nil || views[1].State.Error != "not reached yet" || len(views[1].Groups) != 0 {
		t.Errorf("nas view %+v", views[1])
	}
}

// Cached runs from many goroutines in serve (fleet requests, phone
// streams): it must not write the Merger, StaleAfter unset included.
func TestCachedConcurrent(t *testing.T) {
	f := newFakeMerger(t)
	f.StaleAfter = 0
	testRecord(t, f.Store, "homelab")
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if v := f.Cached(); len(v) != 1 {
				t.Errorf("views = %d", len(v))
			}
		})
	}
	wg.Wait()
	if f.StaleAfter != 0 {
		t.Errorf("Cached wrote StaleAfter = %v", f.StaleAfter)
	}
}
