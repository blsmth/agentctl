package hosts

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"
)

func TestHostCan(t *testing.T) {
	read := Host{Name: "homelab", Scopes: []string{ScopeRead}}
	act := Host{Name: "homelab", Scopes: []string{ScopeRead, ScopeAct}}
	none := Host{Name: "homelab"}
	tests := []struct {
		name string
		h    Host
		a    Action
		ok   bool
	}{
		{"view read", read, ActionView, true},
		{"view none", none, ActionView, false},
		{"input read", read, ActionInput, false},
		{"input act", act, ActionInput, true},
		{"interrupt read", read, ActionInterrupt, false},
		{"close act", act, ActionClose, true},
		{"sweep act", act, ActionSweep, false},
		{"dispatch act", act, ActionDispatch, false},
		{"shell act", act, ActionShell, false},
		{"resume act", act, ActionResume, false},
		{"unknown", act, Action("bogus"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.h.Can(tc.a)
			if (err == nil) != tc.ok {
				t.Fatalf("Can = %v, want ok=%v", err, tc.ok)
			}
			if err != nil {
				if de, ok := errors.AsType[*DisabledError](err); !ok || de.Reason == "" {
					t.Fatalf("no reason: %v", err)
				}
			}
		})
	}
}

type recorded struct {
	mu    sync.Mutex
	calls []string
}

func (r *recorded) add(s string) { r.mu.Lock(); r.calls = append(r.calls, s); r.mu.Unlock() }
func (r *recorded) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func actionClient(t *testing.T, scopes []string, mux *http.ServeMux) *Client {
	t.Helper()
	ca := newTestCA(t)
	srv := newHostServer(t, ca, mux)
	c, err := NewClient(Host{Name: "homelab", URL: srv.URL, CAPEM: encodeCAPEM(ca.Cert.Raw), Token: "tok", Scopes: scopes})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestClientWindowActions(t *testing.T) {
	var rec recorded
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/sessions/{s}/windows/{w}/{verb}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("X-Agentctl-CSRF") != "1" {
			t.Errorf("headers = %v", r.Header)
		}
		var body struct{ Text string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		rec.add(r.PathValue("s") + "/" + r.PathValue("w") + "/" + r.PathValue("verb") + ":" + body.Text)
		if r.PathValue("verb") == "close" && len(rec.all()) < 3 {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"window cannot be closed: working","code":"not_closable"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	c := actionClient(t, []string{ScopeRead, ScopeAct}, mux)
	ctx := context.Background()
	if err := c.Queue(ctx, "agentctl-proj", "@12", "hello"); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(ctx, "agentctl-proj", "@12"); !IsNotClosable(err) {
		t.Fatalf("close err = %v, want not_closable", err)
	}
	if err := c.Interrupt(ctx, "agentctl-proj", "12"); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(ctx, "agentctl-proj", "@12"); err != nil {
		t.Fatal(err)
	}
	want := []string{"agentctl-proj/12/queue:hello", "agentctl-proj/12/close:", "agentctl-proj/12/interrupt:", "agentctl-proj/12/close:"}
	got := rec.all()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

// A read-only controller never makes the call: the scope is checked here.
func TestClientActionsNeedActScope(t *testing.T) {
	var rec recorded
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(_ http.ResponseWriter, r *http.Request) { rec.add(r.URL.Path) })
	c := actionClient(t, []string{ScopeRead}, mux)
	ctx := context.Background()
	for name, err := range map[string]error{
		"queue":     c.Queue(ctx, "s", "@1", "x"),
		"reply":     c.Reply(ctx, "s", "@1", "x"),
		"interrupt": c.Interrupt(ctx, "s", "@1"),
		"close":     c.Close(ctx, "s", "@1"),
	} {
		if _, ok := errors.AsType[*DisabledError](err); !ok {
			t.Errorf("%s err = %v, want DisabledError", name, err)
		}
	}
	if got := rec.all(); len(got) != 0 {
		t.Fatalf("calls reached the host: %v", got)
	}
}

func TestClientPaneIsCleaned(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/sessions/{s}/windows/{w}/pane", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("lines") != "5" {
			t.Errorf("query = %q", r.URL.RawQuery)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"text": "ok\x1b]0;pwn\x07\nline\x1b[2J", "verdict": "idle"})
	})
	c := actionClient(t, []string{ScopeRead}, mux)
	p, err := c.Pane(context.Background(), "s", "@1", 5)
	if err != nil || p.Text != "ok\nline" {
		t.Fatalf("pane = %+v, %v", p, err)
	}
}

func TestResolveURL(t *testing.T) {
	c, err := NewClient(Host{Name: "homelab", URL: "https://10.0.0.5:8443"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, in, public, want string }{
		{"lan", "/a/abc/1/", "", "https://10.0.0.5:8443/a/abc/1/"},
		{"public", "/a/abc/1/", "https://lab.example.com:8443/", "https://lab.example.com:8443/a/abc/1/"},
		{"public not https", "/a/abc/1/", "http://evil/", "https://10.0.0.5:8443/a/abc/1/"},
		{"absolute refused", "https://evil.example/a", "", ""},
		{"scheme-relative refused", "//evil.example/a", "", ""},
		{"relative refused", "a/b", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := c.ResolveURL(tc.in, tc.public)
			if tc.want == "" {
				if err == nil {
					t.Fatalf("accepted %q -> %q", tc.in, got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestDialTerminal(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/sessions/{s}/windows/{w}/terminal", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("Origin") != "" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		for {
			typ, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			if conn.Write(r.Context(), typ, data) != nil {
				return
			}
		}
	})
	c := actionClient(t, []string{ScopeRead}, mux)
	ctx := t.Context()
	conn, err := c.DialTerminal(ctx, "agentctl-proj", "@12")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	if err := conn.Write(ctx, websocket.MessageBinary, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	typ, data, err := conn.Read(ctx)
	if err != nil || typ != websocket.MessageBinary || string(data) != "hi" {
		t.Fatalf("echo = %v %q %v", typ, data, err)
	}

	noScope := actionClient(t, nil, mux)
	if _, err := noScope.DialTerminal(ctx, "s", "@1"); err == nil {
		t.Fatal("dialled without the read scope")
	}
}
