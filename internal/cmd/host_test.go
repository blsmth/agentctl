package cmd

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/hosts/hoststest"
)

// fakeHost is a remote agentctl serve for `agentctl host` tests.
type fakeHost struct {
	mu       sync.Mutex
	code     string
	token    string
	revoked  bool
	phoneOff bool
	features []string
	agents   []string
	skew     time.Duration
	pairName string
	calls    []string
	// sessions are the tmux sessions GET /v1/fleet reports groups for.
	sessions []string
}

func (f *fakeHost) handler(t *testing.T) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	authed := func(r *http.Request) bool {
		return !f.revoked && r.Header.Get("Authorization") == "Bearer "+f.token
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		if r.Method != http.MethodGet && r.Header.Get("X-Agentctl-CSRF") != "1" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "csrf", "code": "csrf"})
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /healthz":
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": "v2.0.0", "features": f.features, "phone_off": f.phoneOff})
		case "POST /v1/controllers/pair":
			var in struct{ Code, Name string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Code != f.code {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid, used or expired pairing code", "code": "unauthorized"})
				return
			}
			f.code, f.pairName = "", in.Name
			writeJSON(w, http.StatusOK, map[string]any{"controller_id": "c0ffee", "token": f.token, "scopes": []string{"read", "act", "approve"}, "version": "v2.0.0", "features": f.features})
		case "DELETE /v1/controllers/self":
			if !authed(r) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "device not paired", "code": "unauthorized"})
				return
			}
			f.revoked = true
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		case "GET /v1/host":
			if !authed(r) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "device not paired", "code": "unauthorized"})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"server_time": time.Now().Add(f.skew).UTC().Format(time.RFC3339Nano)})
		case "GET /v1/agents":
			if !authed(r) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "device not paired", "code": "unauthorized"})
				return
			}
			var list []map[string]string
			for _, n := range f.agents {
				list = append(list, map[string]string{"name": n, "scope": "global"})
			}
			list = append(list, map[string]string{"name": "proj-only", "scope": "project"})
			writeJSON(w, http.StatusOK, map[string]any{"agents": list})
		case "GET /v1/fleet":
			if !authed(r) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "device not paired", "code": "unauthorized"})
				return
			}
			var groups []map[string]any
			for _, s := range f.sessions {
				groups = append(groups, map[string]any{"session": s, "windows": []any{}})
			}
			writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
		default:
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such endpoint", "code": "not_found"})
		}
	})
	return mux
}

func (f *fakeHost) called(call string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.calls, call)
}

// locked runs fn with the fake's lock held (test-side changes).
func (f *fakeHost) locked(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// fakeState is what tests read back from the fake.
type fakeState struct {
	code, pairName string
	revoked        bool
	calls          []string
}

func (f *fakeHost) snapshot() fakeState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fakeState{code: f.code, pairName: f.pairName, revoked: f.revoked, calls: append([]string(nil), f.calls...)}
}

func poolOf(ca hoststest.CA) *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(ca.Cert)
	return pool
}

// hostTestEnv stubs the host command seams and starts a fake host.
type hostTestEnv struct {
	store *hosts.Store
	fake  *fakeHost
	ca    hoststest.CA
	url   string
	ssh   *fakeSSH
}

// fakeSSH stands in for ssh: it answers the probe with a canned result and
// records each argv. No test ever runs the real ssh.
type fakeSSH struct {
	mu             sync.Mutex
	stdout, stderr string
	code           int
	runs           [][]string
}

func (f *fakeSSH) run(_ context.Context, argv []string) ([]byte, []byte, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, argv)
	return []byte(f.stdout), []byte(f.stderr), f.code, nil
}

func (f *fakeSSH) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runs)
}

func newHostTestEnv(t *testing.T) *hostTestEnv {
	t.Helper()
	store := hosts.NewStore(t.TempDir())
	fake := &fakeHost{
		code:     "PAIRCODE",
		token:    "ctl-secret-token",
		features: []string{"fleet", "events", "approvals", "controller-v1", "write"},
		agents:   []string{"go-engineer", "code-reviewer"},
	}
	ca := hoststest.NewCA(t)
	srv := hoststest.NewServer(t, ca, fake.handler(t))

	prevStore, prevAgent, prevNames, prevMachine, prevSSH := hostStore, hostCallerIsAgent, hostLocalAgentNames, hostLocalMachineName, hostSSHRun
	t.Cleanup(func() {
		hostStore, hostCallerIsAgent, hostLocalAgentNames, hostLocalMachineName, hostSSHRun = prevStore, prevAgent, prevNames, prevMachine, prevSSH
	})
	ssh := &fakeSSH{stdout: "3.6a\nagentctl-agentctl\n"}
	hostStore = func() (*hosts.Store, error) { return store, nil }
	hostCallerIsAgent = func() bool { return false }
	hostLocalAgentNames = func() ([]string, error) { return []string{"go-engineer", "code-reviewer"}, nil }
	hostLocalMachineName = func() string { return "laptop" }
	hostSSHRun = ssh.run
	return &hostTestEnv{store: store, fake: fake, ca: ca, url: srv.URL, ssh: ssh}
}

func (e *hostTestEnv) add(t *testing.T) {
	t.Helper()
	var out bytes.Buffer
	if err := RunHostAdd(t.Context(), &out, HostAddOptions{Name: "homelab", URL: e.url, Code: "PAIRCODE", Fingerprint: e.ca.Fingerprint()}); err != nil {
		t.Fatalf("host add: %v\n%s", err, out.String())
	}
}

func TestRunHostAdd(t *testing.T) {
	e := newHostTestEnv(t)
	var out bytes.Buffer
	err := RunHostAdd(t.Context(), &out, HostAddOptions{Name: "homelab", URL: e.url + "/", Code: " PAIRCODE ", Fingerprint: e.ca.Fingerprint()})
	if err != nil {
		t.Fatalf("host add: %v", err)
	}
	if !strings.Contains(out.String(), "scopes:") || !strings.Contains(out.String(), "read,act,approve") {
		t.Errorf("output does not show the scopes granted:\n%s", out.String())
	}
	if strings.Contains(out.String(), e.fake.token) {
		t.Fatalf("output leaks the token:\n%s", out.String())
	}
	h, err := e.store.Load("homelab")
	if err != nil {
		t.Fatal(err)
	}
	if h.Token != e.fake.token || h.ControllerID != "c0ffee" || h.CASHA256 != e.ca.Fingerprint() || h.CAPEM == "" || h.URL != e.url || h.RemoteVersion != "v2.0.0" {
		t.Errorf("saved record = %+v", h)
	}
	fi, err := os.Stat(filepath.Join(e.store.Dir(), "homelab.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("record mode = %v, %v", fi.Mode(), err)
	}
	if e.fake.snapshot().pairName != "laptop" {
		t.Errorf("pair name = %q", e.fake.pairName)
	}

	// Pairing the same name again is refused before contacting the host.
	if err := RunHostAdd(t.Context(), &out, HostAddOptions{Name: "homelab", URL: e.url, Code: "X", Fingerprint: e.ca.Fingerprint()}); err == nil || !strings.Contains(err.Error(), "already paired") {
		t.Errorf("second add: err = %v", err)
	}
}

func TestRunHostAddRefusals(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(e *hostTestEnv)
		opts    func(e *hostTestEnv) HostAddOptions
		wantErr string
		// contacted reports whether the host may have been reached.
		contacted bool
	}{
		{
			name:    "agent session",
			prepare: func(*hostTestEnv) { hostCallerIsAgent = func() bool { return true } },
			opts: func(e *hostTestEnv) HostAddOptions {
				return HostAddOptions{Name: "homelab", URL: e.url, Code: "PAIRCODE", Fingerprint: e.ca.Fingerprint()}
			},
			wantErr: "human-only",
		},
		{
			name: "no fingerprint for a private CA",
			opts: func(e *hostTestEnv) HostAddOptions {
				return HostAddOptions{Name: "homelab", URL: e.url, Code: "PAIRCODE"}
			},
			wantErr:   "--fingerprint",
			contacted: true,
		},
		{
			name: "wrong fingerprint",
			opts: func(e *hostTestEnv) HostAddOptions {
				return HostAddOptions{Name: "homelab", URL: e.url, Code: "PAIRCODE", Fingerprint: hoststest.NewCA(t).Fingerprint()}
			},
			wantErr:   "fingerprint",
			contacted: true,
		},
		{
			name: "wrong code",
			opts: func(e *hostTestEnv) HostAddOptions {
				return HostAddOptions{Name: "homelab", URL: e.url, Code: "NOPE", Fingerprint: e.ca.Fingerprint()}
			},
			wantErr:   "expired pairing code",
			contacted: true,
		},
		{
			name:    "host without controllers",
			prepare: func(e *hostTestEnv) { e.fake.features = []string{"fleet"} },
			opts: func(e *hostTestEnv) HostAddOptions {
				return HostAddOptions{Name: "homelab", URL: e.url, Code: "PAIRCODE", Fingerprint: e.ca.Fingerprint()}
			},
			wantErr:   "does not accept controllers",
			contacted: true,
		},
		{
			name: "bad name",
			opts: func(e *hostTestEnv) HostAddOptions {
				return HostAddOptions{Name: "local", URL: e.url, Code: "PAIRCODE", Fingerprint: e.ca.Fingerprint()}
			},
			wantErr: "reserved",
		},
		{
			name: "http url",
			opts: func(e *hostTestEnv) HostAddOptions {
				return HostAddOptions{Name: "homelab", URL: strings.Replace(e.url, "https", "http", 1), Code: "PAIRCODE"}
			},
			wantErr: "https://",
		},
		{
			name: "empty code",
			opts: func(e *hostTestEnv) HostAddOptions {
				return HostAddOptions{Name: "homelab", URL: e.url, Code: "  ", Fingerprint: e.ca.Fingerprint()}
			},
			wantErr: "--code",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newHostTestEnv(t)
			if tt.prepare != nil {
				e.fake.locked(func() { tt.prepare(e) })
			}
			var out bytes.Buffer
			err := RunHostAdd(t.Context(), &out, tt.opts(e))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
			}
			if e.store.Exists("homelab") || e.store.Exists("local") {
				t.Error("a record was saved")
			}
			if !tt.contacted && len(e.fake.snapshot().calls) > 0 {
				t.Errorf("host contacted: %v", e.fake.calls)
			}
			if e.fake.called("POST /v1/controllers/pair") && e.fake.snapshot().code == "" {
				t.Error("the pairing code was consumed")
			}
		})
	}
}

// TestRunHostAddPublicCertificate: a host whose chain verifies against the
// system roots is paired without a fingerprint and stored unpinned.
func TestRunHostAddPublicCertificate(t *testing.T) {
	e := newHostTestEnv(t)
	t.Cleanup(hosts.SetSystemRootsForTest(poolOf(e.ca)))
	var out bytes.Buffer
	if err := RunHostAdd(t.Context(), &out, HostAddOptions{Name: "homelab", URL: e.url, Code: "PAIRCODE"}); err != nil {
		t.Fatal(err)
	}
	h, err := e.store.Load("homelab")
	if err != nil {
		t.Fatal(err)
	}
	if h.CAPEM != "" || h.CASHA256 != "" {
		t.Errorf("public host stored a pin: %+v", h)
	}
	if !strings.Contains(out.String(), "publicly trusted") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestRunHostList(t *testing.T) {
	e := newHostTestEnv(t)
	var out bytes.Buffer
	if err := RunHostList(t.Context(), &out, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "No remote hosts") {
		t.Errorf("empty list output:\n%s", out.String())
	}
	e.add(t)
	// A second host that does not answer.
	if err := e.store.Save(hosts.Host{Name: "gone", URL: "https://127.0.0.1:1", Token: "t2", Scopes: []string{"read"}}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := RunHostList(t.Context(), &out, false); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"NAME", "homelab", "read,act,approve", "yes", "v2.0.0", "gone", "no"} {
		if !strings.Contains(text, want) {
			t.Errorf("list output lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, e.fake.token) || strings.Contains(text, "t2\t") {
		t.Fatalf("list leaks a token:\n%s", text)
	}

	out.Reset()
	if err := RunHostList(t.Context(), &out, true); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), e.fake.token) || strings.Contains(out.String(), `"token"`) {
		t.Fatalf("list --json leaks the token:\n%s", out.String())
	}
	var rows []hostListEntry
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Name != "gone" || rows[0].Reachable || rows[0].Error == "" || rows[1].Name != "homelab" || !rows[1].Reachable || !rows[1].Pinned {
		t.Errorf("rows = %+v", rows)
	}
}

func TestRunHostRm(t *testing.T) {
	t.Run("revokes then deletes", func(t *testing.T) {
		e := newHostTestEnv(t)
		e.add(t)
		var out bytes.Buffer
		if err := RunHostRm(t.Context(), &out, "homelab"); err != nil {
			t.Fatal(err)
		}
		if !e.fake.snapshot().revoked {
			t.Error("the credential was not revoked on the host")
		}
		if e.store.Exists("homelab") {
			t.Error("the record is still there")
		}
		if !strings.Contains(out.String(), "revoked") {
			t.Errorf("output:\n%s", out.String())
		}
	})
	t.Run("unreachable host still deleted", func(t *testing.T) {
		e := newHostTestEnv(t)
		if err := e.store.Save(hosts.Host{Name: "gone", URL: "https://127.0.0.1:1", ControllerID: "abc", Token: "t", Scopes: []string{"read"}}); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := RunHostRm(t.Context(), &out, "gone"); err != nil {
			t.Fatal(err)
		}
		if e.store.Exists("gone") {
			t.Error("the record is still there")
		}
		if !strings.Contains(out.String(), "serve devices rm abc") {
			t.Errorf("output does not say how to revoke on the host:\n%s", out.String())
		}
	})
	t.Run("agent session refused", func(t *testing.T) {
		e := newHostTestEnv(t)
		e.add(t)
		hostCallerIsAgent = func() bool { return true }
		var out bytes.Buffer
		if err := RunHostRm(t.Context(), &out, "homelab"); err == nil || !strings.Contains(err.Error(), "human-only") {
			t.Fatalf("err = %v", err)
		}
		if !e.store.Exists("homelab") || e.fake.snapshot().revoked {
			t.Error("an agent session removed the host")
		}
	})
	t.Run("unknown host", func(t *testing.T) {
		newHostTestEnv(t)
		var out bytes.Buffer
		if err := RunHostRm(t.Context(), &out, "nope"); err == nil {
			t.Fatal("removing an unknown host succeeded")
		}
	})
}

func TestRunHostDoctor(t *testing.T) {
	tests := []struct {
		name     string
		prepare  func(e *hostTestEnv)
		wantFail bool
		want     []string
	}{
		{
			name: "healthy",
			want: []string{"ok    reach: TLS verified against the pinned CA", "ok    features:", "ok    allow_write: on", "ok    credential: accepted", "ok    clock:", "ok    agents: the same 2 global agents", "warn  version: host runs v2.0.0, this machine v1.0.0"},
		},
		{
			name: "phone off, write off, skew, agent drift",
			prepare: func(e *hostTestEnv) {
				e.fake.phoneOff, e.fake.skew, e.fake.agents = true, 5*time.Minute, []string{"go-engineer", "qa"}
			},
			want: []string{"warn  phone access is off", "warn  clock: the host is 5m0s off", "warn  agents only on this machine: code-reviewer", "warn  agents only on the host: qa"},
		},
		{
			name:     "missing features",
			prepare:  func(e *hostTestEnv) { e.fake.features = []string{"controller-v1", "fleet"} },
			wantFail: true,
			want:     []string{"FAIL  features: the host lacks events, approvals", "warn  allow_write: off"},
		},
		{
			name:     "revoked credential",
			prepare:  func(e *hostTestEnv) { e.fake.revoked = true },
			wantFail: true,
			want:     []string{"FAIL  credential: refused by the host (revoked?)"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newHostTestEnv(t)
			e.add(t)
			if tt.prepare != nil {
				e.fake.locked(func() { tt.prepare(e) })
			}
			var out bytes.Buffer
			err := RunHostDoctor(t.Context(), &out, "homelab", "v1.0.0")
			if (err != nil) != tt.wantFail {
				t.Fatalf("err = %v, wantFail %v\n%s", err, tt.wantFail, out.String())
			}
			for _, w := range tt.want {
				if !strings.Contains(out.String(), w) {
					t.Errorf("doctor output lacks %q:\n%s", w, out.String())
				}
			}
		})
	}
	t.Run("unknown host", func(t *testing.T) {
		newHostTestEnv(t)
		var out bytes.Buffer
		if err := RunHostDoctor(t.Context(), &out, "nope", "v1"); !errors.Is(err, hosts.ErrNotFound) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestErrHostHumanOnlyNamesWindow(t *testing.T) {
	prev := hostCallerWindow
	t.Cleanup(func() { hostCallerWindow = prev })
	tests := []struct {
		name, id, agent string
		want            []string
	}{
		{"window and agent", "@12", "worker", []string{"human-only", "@12", `"worker"`, "brand-new tmux window", "outside tmux"}},
		{"window only", "@12", "", []string{"@12", "has (or had) an agent session", "brand-new tmux window"}},
		{"unknown", "", "", []string{"treated as an agent session", "outside tmux"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hostCallerWindow = func() (string, string) { return tt.id, tt.agent }
			got := errHostHumanOnly("add").Error()
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("%q missing %q", got, w)
				}
			}
		})
	}
}
