package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/hosts/hoststest"
)

// hostServer starts a TLS host answering mux and stubs the seams so
// <homelab>:<window> resolves to window @12 in session agentctl-agentctl on it.
func hostServer(t *testing.T, scopes []string, mux *http.ServeMux) {
	t.Helper()
	ca := hoststest.NewCA(t)
	srv := hoststest.NewServer(t, ca, mux)
	h := hosts.Host{Name: "homelab", URL: srv.URL, CAPEM: ca.PEM(), Token: "tok", Scopes: scopes}
	g := remoteGroup("homelab", nil, remoteWin("@12", "go-engineer", "working", "a3f9", "#42 · Fix thing"))
	stubRemote(t, []fleet.Group{g}, nil)
	oldClient := hostClientFn
	t.Cleanup(func() { hostClientFn = oldClient })
	hostClientFn = func(string) (*hosts.Client, error) { return hosts.NewClient(h) }
}

type termHost struct {
	mu        sync.Mutex
	got       bytes.Buffer
	conns     atomic.Int32
	readOnly  bool
	dropFirst bool
}

func (th *termHost) received() string {
	th.mu.Lock()
	defer th.mu.Unlock()
	return th.got.String()
}

func (th *termHost) mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/sessions/{s}/windows/{w}/terminal", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		n := th.conns.Add(1)
		if th.dropFirst && n == 1 {
			_ = conn.Close(websocket.StatusInternalError, "boom")
			return
		}
		ro := "false"
		if th.readOnly {
			ro = "true"
		}
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"size","cols":100,"rows":30,"read_only":`+ro+`}`))
		_ = conn.Write(r.Context(), websocket.MessageBinary, []byte("SCREEN"))
		for {
			typ, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				th.mu.Lock()
				th.got.Write(data)
				th.mu.Unlock()
				_ = conn.Write(r.Context(), websocket.MessageBinary, []byte("echo:"+string(data)))
			}
		}
	})
	return mux
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func newBridge(t *testing.T, out io.Writer, readOnly bool) *termBridge {
	t.Helper()
	c, err := hostClientFn("homelab")
	if err != nil {
		t.Fatal(err)
	}
	return &termBridge{
		out: out, label: "homelab:@12", readOnly: readOnly,
		dial: func(ctx context.Context) (*websocket.Conn, error) {
			return c.DialTerminal(ctx, "agentctl-agentctl", "@12")
		},
		min: time.Millisecond, max: 5 * time.Millisecond,
	}
}

func TestTermBridgePipesBothWays(t *testing.T) {
	th := &termHost{}
	hostServer(t, []string{hosts.ScopeRead, hosts.ScopeAct}, th.mux())
	out := &syncBuf{}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- newBridge(t, out, false).run(t.Context(), pr) }()

	waitFor(t, "screen", func() bool { return strings.Contains(out.String(), "SCREEN") })
	if !strings.Contains(out.String(), "[homelab:@12 ws 100x30 live, ctrl-] to leave]") {
		t.Errorf("no size header: %q", out.String())
	}
	_, _ = pw.Write([]byte("ab"))
	waitFor(t, "echo", func() bool { return strings.Contains(out.String(), "echo:ab") })
	_, _ = pw.Write([]byte{termLeaveKey})
	if err := <-done; err != nil {
		t.Fatalf("run = %v", err)
	}
	if got := th.received(); got != "ab" {
		t.Errorf("host got %q", got)
	}
}

func TestTermBridgeDropsInputWhenReadOnly(t *testing.T) {
	for name, tc := range map[string]struct{ local, host bool }{
		"flag": {true, false}, "host says read_only": {false, true},
	} {
		t.Run(name, func(t *testing.T) {
			th := &termHost{readOnly: tc.host}
			hostServer(t, []string{hosts.ScopeRead, hosts.ScopeAct}, th.mux())
			out := &syncBuf{}
			pr, pw := io.Pipe()
			done := make(chan error, 1)
			go func() { done <- newBridge(t, out, tc.local).run(t.Context(), pr) }()
			waitFor(t, "header", func() bool { return strings.Contains(out.String(), "read-only") })
			_, _ = pw.Write([]byte("zz"))
			_, _ = pw.Write([]byte{termLeaveKey})
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if got := th.received(); got != "" {
				t.Errorf("host received %q while read-only", got)
			}
		})
	}
}

func TestTermBridgeReconnects(t *testing.T) {
	th := &termHost{dropFirst: true}
	hostServer(t, []string{hosts.ScopeRead}, th.mux())
	out := &syncBuf{}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- newBridge(t, out, false).run(t.Context(), pr) }()
	waitFor(t, "screen after reconnect", func() bool { return strings.Contains(out.String(), "SCREEN") })
	if !strings.Contains(out.String(), "retrying in") || th.conns.Load() < 2 {
		t.Errorf("no reconnect: conns=%d out=%q", th.conns.Load(), out.String())
	}
	_, _ = pw.Write([]byte{termLeaveKey})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestHostTermRefusesNonHostRefs(t *testing.T) {
	stubRemote(t, nil, nil)
	for _, ref := range []string{"@12", "12", "agentctl-x:@3", "elsewhere:@12", "homelab:"} {
		err := RunHostTerm(t.Context(), HostTermOptions{Ref: ref, Out: io.Discard})
		if err == nil {
			t.Errorf("RunHostTerm(%q) accepted a non-host ref", ref)
		}
	}
}

func TestHostSendQueuesOnTheHost(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/sessions/{s}/windows/{w}/queue", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Text string }
		_ = json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		calls = append(calls, r.PathValue("s")+"/"+r.PathValue("w")+": "+b.Text)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	hostServer(t, []string{hosts.ScopeRead, hosts.ScopeAct}, mux)
	var out bytes.Buffer
	if err := RunHostSend(t.Context(), &out, nil, "homelab:@12", "  please rebase "); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0] != "agentctl-agentctl/12: please rebase" {
		t.Fatalf("calls = %v", calls)
	}
	if !strings.Contains(out.String(), "homelab:@12") {
		t.Errorf("out = %q", out.String())
	}
	// No text and no terminal to prompt on is an error, not an empty send.
	if err := RunHostSend(t.Context(), &out, nil, "homelab:@12", ""); err == nil {
		t.Error("sent an empty message")
	}
	// A prefix that is not a host never reaches anything.
	for _, ref := range []string{"@12", "other:@12", "agentctl-x:@3"} {
		if err := RunHostSend(t.Context(), &out, nil, ref, "x"); err == nil {
			t.Errorf("RunHostSend(%q) accepted a non-host ref", ref)
		}
	}
	if len(calls) != 1 {
		t.Errorf("extra calls: %v", calls)
	}
}

func TestHostSendReadOnlyCredentialNeverCalls(t *testing.T) {
	var hit atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(http.ResponseWriter, *http.Request) { hit.Store(true) })
	hostServer(t, []string{hosts.ScopeRead}, mux)
	err := RunHostSend(t.Context(), io.Discard, nil, "homelab:@12", "hi")
	if err == nil || !strings.Contains(err.Error(), "act scope") {
		t.Fatalf("err = %v", err)
	}
	if hit.Load() {
		t.Error("the host was called")
	}
}

func TestArtifactHostListAndURL(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/artifacts", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"artifacts":[
{"id":"abc123","title":"Report\u001b]0;x\u0007","kind":"markdown","agent":"go-engineer","project":"proj","updated":"2026-12-17T10:00:00Z","rev_count":2,"raw_url":"/a/abc123/2/"},
{"id":"evil","title":"t","kind":"html","updated":"2026-12-17T10:00:00Z","rev_count":1,"raw_url":"https://evil.example/x"}]}`))
	})
	mux.HandleFunc("GET /v1/host", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"agentctl":{"public_url":"https://lab.example.com:8443/"}}`))
	})
	hostServer(t, []string{hosts.ScopeRead}, mux)

	var out bytes.Buffer
	if err := RunArtifactURLHost(t.Context(), &out, "homelab", "abc123"); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "https://lab.example.com:8443/a/abc123/2/" {
		t.Errorf("url = %q", got)
	}
	if err := RunArtifactURLHost(t.Context(), &out, "homelab", "evil"); err == nil {
		t.Error("printed a link that is not on the host")
	}
	if err := RunArtifactURLHost(t.Context(), &out, "homelab", "nope"); err == nil {
		t.Error("found a missing artifact")
	}
	if err := RunArtifactURLHost(t.Context(), &out, "other", "abc123"); err == nil {
		t.Error("accepted an unpaired host")
	}
}

// Retries redraw one status block in place: each one moves the cursor back up
// instead of adding lines, and the raw dial error is cut.
func TestTermBridgeRetryStatusRedrawsInPlace(t *testing.T) {
	out := &syncBuf{}
	long := strings.Repeat("e", 300)
	var tries atomic.Int32
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := &termBridge{out: out, label: "homelab:@12", min: time.Millisecond, max: time.Millisecond,
		dial: func(context.Context) (*websocket.Conn, error) {
			if tries.Add(1) >= 4 {
				cancel()
			}
			return nil, errors.New(long)
		}}
	if err := b.run(ctx, pr); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.HasPrefix(got, "\r\n\r\x1b[Kconnecting to homelab:@12…") {
		t.Errorf("no connecting line first: %q", got)
	}
	retries := strings.Count(got, "unreachable · retrying in")
	if retries < 3 || !strings.Contains(got, "(attempt 3)") {
		t.Errorf("retries = %d: %q", retries, got)
	}
	// One cursor-up per status redraw (connecting + each retry), one blank
	// line opened in total: nothing stacks.
	if up, nl := strings.Count(got, "\x1b[A"), strings.Count(got, "\r\n"); up != retries+1 || nl != up+1 {
		t.Errorf("cursor-ups = %d, newlines = %d, retries = %d", up, nl, retries)
	}
	if strings.Contains(got, long) {
		t.Error("the dial error was not cut")
	}
}
