package serve

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/blsmth/agentctl/internal/launchopts"
)

// fakePreflight reports the harnesses in missing as not installed and counts
// calls, so no test looks a binary up on PATH.
type fakePreflight struct {
	mu      sync.Mutex
	missing map[string]bool
	calls   map[string]int
}

func (f *fakePreflight) check(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[name]++
	if f.missing[name] {
		return errors.New("not on PATH /secret/bin")
	}
	return nil
}

func values(cs []launchopts.ModelChoice) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Value)
	}
	return out
}

func newHarnessEnv(t *testing.T, cfg LaunchConfig, pf *fakePreflight) *writeEnv {
	t.Helper()
	return newWriteEnvWith(t, true, func(o *Options) {
		o.LaunchConfig = fakeLaunchCfg{cfg}
		o.OllamaModels = (&fakeOllama{models: []string{"qwen3", "llama3"}}).list
		o.HarnessPreflight = pf.check
	})
}

func TestLaunchOptionsHarnesses(t *testing.T) {
	tests := []struct {
		name        string
		agentH      string
		agentModel  string
		missing     map[string]bool
		wantDefault string
		wantCodex   []string // codex model values
	}{
		{name: "claude agent", wantDefault: "claude", wantCodex: []string{"inherit"}},
		{name: "codex agent", agentH: "codex", agentModel: "gpt-5.5", wantDefault: "codex", wantCodex: []string{"gpt-5.5", "inherit"}},
		{name: "unknown configured falls back", agentH: "bogus", wantDefault: "claude", wantCodex: []string{"inherit"}},
		{name: "codex missing", missing: map[string]bool{"codex": true}, wantDefault: "claude", wantCodex: []string{"inherit"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := testLaunchConfig()
			cfg.AgentHarness, cfg.AgentModel = tt.agentH, tt.agentModel
			pf := &fakePreflight{missing: tt.missing}
			e := newHarnessEnv(t, cfg, pf)
			w := e.get(optsPath)
			if w.Code != 200 {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			var got launchOptionsBody
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Defaults.Harness != tt.wantDefault {
				t.Errorf("defaults.harness = %q, want %q", got.Defaults.Harness, tt.wantDefault)
			}
			var names []string
			for _, h := range got.Harnesses {
				names = append(names, h.Name)
				if h.Default != (h.Name == tt.wantDefault) {
					t.Errorf("%s default = %v", h.Name, h.Default)
				}
				if h.Installed == tt.missing[h.Name] {
					t.Errorf("%s installed = %v", h.Name, h.Installed)
				}
				if h.Installed != (h.Note == "") {
					t.Errorf("%s note = %q with installed %v", h.Name, h.Note, h.Installed)
				}
				if h.Backends != (h.Name != "codex") {
					t.Errorf("%s backends = %v", h.Name, h.Backends)
				}
				if h.Name == "codex" {
					if vs := values(h.Models); strings.Join(vs, ",") != strings.Join(tt.wantCodex, ",") {
						t.Errorf("codex models = %v, want %v", vs, tt.wantCodex)
					}
				} else if h.Models != nil {
					t.Errorf("%s carries its own models: %v", h.Name, h.Models)
				}
			}
			if strings.Join(names, ",") != "claude,codex,pi" {
				t.Errorf("harnesses = %v", names)
			}
			if tt.missing["codex"] {
				if !strings.Contains(w.Body.String(), "codex not installed: install Codex CLI or pick claude") {
					t.Errorf("note missing: %s", w.Body)
				}
				if strings.Contains(w.Body.String(), "/secret/bin") {
					t.Error("raw preflight error leaked")
				}
			}
			for h, n := range pf.calls {
				if n != 1 {
					t.Errorf("preflight %s ran %d times, want once", h, n)
				}
			}
			if len(pf.calls) != 3 {
				t.Errorf("preflight calls = %v", pf.calls)
			}
		})
	}
}

func TestLaunchHarnessFeatureAdvertised(t *testing.T) {
	e := newLaunchEnv(t, &fakeOllama{})
	for _, f := range e.Server.router.Features() {
		if f == "launch-harness" {
			return
		}
	}
	t.Error("launch-harness feature not advertised")
}

func TestDispatchHarness(t *testing.T) {
	const base = `"agent":"go-engineer","project_dir":"/code/proj","prompt":"p"`
	tests := []struct {
		name       string
		agentH     string
		agentModel string
		missing    map[string]bool
		extra      string
		wantCode   int
		wantErr    string // error code
		wantMsg    string // substring of the error message
		// want is the DispatchRequest launch fields on success.
		harness, backend, model, effort string
	}{
		{name: "claude explicit on claude agent", extra: `,"harness":"claude"`, wantCode: 200},
		{name: "codex", extra: `,"harness":"codex"`, wantCode: 200, harness: "codex"},
		{name: "pi with backend", extra: `,"harness":"pi","backend":"local","model":"llama3"`, wantCode: 200, harness: "pi", backend: "local", model: "llama3"},
		{name: "codex ignores backend", extra: `,"harness":"codex","backend":"local","model":"inherit","effort":"max"`, wantCode: 200, harness: "codex", effort: "max"},
		{name: "codex ignores forced anthropic", extra: `,"harness":"codex","backend":"none"`, wantCode: 200, harness: "codex"},
		{name: "codex own model", extra: `,"harness":"codex","model":"gpt-5.5"`, wantCode: 200, harness: "codex", model: "gpt-5.5"},
		{name: "codex rejects claude alias", extra: `,"harness":"codex","model":"opus"`, wantCode: 400, wantErr: codeBadRequest, wantMsg: "Claude model"},
		{name: "codex rejects claude id", extra: `,"harness":"codex","model":"claude-opus-4"`, wantCode: 400, wantErr: codeBadRequest, wantMsg: "Claude model"},
		{name: "codex still rejects unknown backend", extra: `,"harness":"codex","backend":"nope"`, wantCode: 400, wantErr: codeBadRequest, wantMsg: "unknown backend"},
		{name: "unknown harness", extra: `,"harness":"gemini"`, wantCode: 400, wantErr: codeBadRequest, wantMsg: "unknown harness"},
		{name: "harness case not folded", extra: `,"harness":"Codex"`, wantCode: 400, wantErr: codeBadRequest, wantMsg: "unknown harness"},
		{name: "harness with shell", extra: `,"harness":"codex; rm -rf ~"`, wantCode: 400, wantErr: codeBadRequest},
		{name: "uninstalled harness", missing: map[string]bool{"codex": true}, extra: `,"harness":"codex"`, wantCode: 409, wantErr: codeHarnessNotInstalled, wantMsg: "codex not installed: install Codex CLI or pick claude"},
		{name: "codex agent default drops backend", agentH: "codex", extra: `,"backend":"anthropic","model":"inherit"`, wantCode: 200},
		{name: "codex agent picked back to claude", agentH: "codex", extra: `,"harness":"claude","backend":"anthropic","model":"opus"`, wantCode: 200, harness: "claude", model: "opus"},
		{name: "codex agent own model is default", agentH: "codex", agentModel: "gpt-5.5", extra: `,"harness":"codex","model":"gpt-5.5"`, wantCode: 200},
		{name: "uninstalled default not checked without field", agentH: "codex", missing: map[string]bool{"codex": true}, wantCode: 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := testLaunchConfig()
			cfg.AgentHarness, cfg.AgentModel = tt.agentH, tt.agentModel
			e := newHarnessEnv(t, cfg, &fakePreflight{missing: tt.missing})
			w := e.post("/v1/dispatch", `{`+base+tt.extra+`}`)
			if w.Code != tt.wantCode {
				t.Fatalf("status %d, want %d: %s", w.Code, tt.wantCode, w.Body)
			}
			if tt.wantCode != http.StatusOK {
				if code := errCode(t, w); code != tt.wantErr {
					t.Errorf("error code %q, want %q", code, tt.wantErr)
				}
				if !strings.Contains(w.Body.String(), tt.wantMsg) {
					t.Errorf("body %s lacks %q", w.Body, tt.wantMsg)
				}
				if len(e.disp.got) != 0 {
					t.Errorf("dispatched %+v", e.disp.got)
				}
				return
			}
			if len(e.disp.got) != 1 {
				t.Fatalf("dispatch = %+v", e.disp.got)
			}
			got := e.disp.got[0]
			if got.Harness != tt.harness || got.Backend != tt.backend || got.Model != tt.model || got.Effort != tt.effort {
				t.Errorf("got harness=%q backend=%q model=%q effort=%q, want %q %q %q %q",
					got.Harness, got.Backend, got.Model, got.Effort, tt.harness, tt.backend, tt.model, tt.effort)
			}
		})
	}
}

func TestDispatchHarnessAudited(t *testing.T) {
	e := newHarnessEnv(t, testLaunchConfig(), &fakePreflight{})
	if w := e.post("/v1/dispatch", `{"agent":"go-engineer","project_dir":"/code/proj","prompt":"p","harness":"codex"}`); w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	lines := e.auditLines(t)
	if len(lines) == 0 || lines[0].Harness != "codex" {
		t.Errorf("audit lacks harness: %+v", lines)
	}
}

// A request without the harness field launches exactly as before: the
// resolved overrides match a pre-harness server's, and no harness is sent.
func TestDispatchWithoutHarnessUnchanged(t *testing.T) {
	const base = `"agent":"go-engineer","project_dir":"/code/proj","prompt":"p"`
	for _, tt := range []struct{ name, extra, backend, model, effort string }{
		{"no launch fields", ``, "", "", ""},
		{"anthropic override", `,"backend":"anthropic","model":"opus","effort":"max"`, "", "opus", "max"},
		{"ollama pick", `,"backend":"local","model":"llama3"`, "local", "llama3", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pf := &fakePreflight{}
			e := newHarnessEnv(t, testLaunchConfig(), pf)
			if w := e.post("/v1/dispatch", `{`+base+tt.extra+`}`); w.Code != 200 {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			got := e.disp.got[0]
			if got.Harness != "" || got.Backend != tt.backend || got.Model != tt.model || got.Effort != tt.effort {
				t.Errorf("got %+v", got)
			}
			if len(pf.calls) != 0 {
				t.Errorf("preflight ran without a harness field: %v", pf.calls)
			}
		})
	}
}
