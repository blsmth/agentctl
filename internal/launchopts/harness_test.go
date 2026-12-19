package launchopts

import (
	"slices"
	"strings"
	"testing"
)

func TestAgentHarness(t *testing.T) {
	tests := []struct{ configured, want string }{
		{"", "claude"},
		{"codex", "codex"},
		{"Codex", "codex"},
		{"pi", "pi"},
		{"bogus", "claude"},
	}
	for _, tt := range tests {
		t.Run(tt.configured, func(t *testing.T) {
			if got := AgentHarness(tt.configured); got != tt.want {
				t.Errorf("AgentHarness(%q) = %q, want %q", tt.configured, got, tt.want)
			}
			if got := (Inputs{AgentHarness: tt.configured}).DefaultHarness(); got != tt.want {
				t.Errorf("DefaultHarness = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHarnessChoicesClaudeFirst(t *testing.T) {
	got := HarnessChoices()
	if strings.Join(got, ",") != "claude,codex,pi" {
		t.Errorf("HarnessChoices = %v", got)
	}
}

func TestHasBackends(t *testing.T) {
	for h, want := range map[string]bool{"claude": true, "pi": true, "codex": false} {
		if got := HasBackends(h); got != want {
			t.Errorf("HasBackends(%q) = %v, want %v", h, got, want)
		}
	}
}

func TestCodexDefaultModel(t *testing.T) {
	tests := []struct {
		name, backend, model, want string
	}{
		{"no model", "", "", Inherit},
		{"codex model kept", "", "gpt-5.5", "gpt-5.5"},
		{"claude alias dropped", "", "opus", Inherit},
		{"claude id dropped", "", "claude-opus-4", Inherit},
		{"backend model dropped", "local", "qwen3", Inherit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := Inputs{AgentBackend: tt.backend, AgentModel: tt.model}
			if got := in.CodexDefaultModel(); got != tt.want {
				t.Errorf("CodexDefaultModel = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHarnessDefaultModelAndChoices(t *testing.T) {
	in := testInputs()
	in.AgentModel = "sonnet"
	if got := in.HarnessDefaultModel("claude", BackendAnthropic); got != "sonnet" {
		t.Errorf("claude default = %q", got)
	}
	if got := in.HarnessDefaultModel("pi", "local"); got != "qwen3" {
		t.Errorf("pi default = %q", got)
	}
	if got := in.HarnessDefaultModel("codex", BackendAnthropic); got != Inherit {
		t.Errorf("codex default = %q, want inherit (sonnet is a Claude model)", got)
	}
	if got := values(in.HarnessModelChoices("codex", BackendAnthropic)); !slices.Equal(got, []string{Inherit}) {
		t.Errorf("codex choices = %v", got)
	}
	in.AgentModel = "gpt-5.5"
	cs := in.HarnessModelChoices("codex", "local")
	if got := values(cs); !slices.Equal(got, []string{"gpt-5.5", Inherit}) || !cs[0].Default {
		t.Errorf("codex choices = %+v", cs)
	}
	if got, want := values(in.HarnessModelChoices("claude", BackendAnthropic)), values(in.ModelChoices(BackendAnthropic)); !slices.Equal(got, want) {
		t.Errorf("claude choices = %v, want ModelChoices %v", got, want)
	}
}

func TestHarnessResults(t *testing.T) {
	tests := []struct {
		name                   string
		in                     Inputs
		h, backend, model      string
		wantBackend, wantModel string
		wantHarness            string
	}{
		{name: "claude default", h: "claude", backend: BackendAnthropic, model: Inherit},
		{name: "codex ignores backend", h: "codex", backend: "local", model: Inherit, wantHarness: "codex"},
		{name: "codex explicit model", h: "codex", backend: BackendAnthropic, model: "gpt-5.5", wantModel: "gpt-5.5", wantHarness: "codex"},
		{name: "codex default model dropped", in: Inputs{AgentModel: "gpt-5.5", AgentHarness: "codex"}, h: "codex", backend: BackendAnthropic, model: "gpt-5.5"},
		{name: "claude over codex agent is explicit", in: Inputs{AgentHarness: "codex"}, h: "claude", backend: BackendAnthropic, model: "opus", wantModel: "opus", wantHarness: "claude"},
		{name: "pi keeps backend", h: "pi", backend: "local", model: "qwen3", wantBackend: "local", wantHarness: "pi"},
		{name: "codex drops forced anthropic", in: Inputs{AgentBackend: "local"}, h: "codex", backend: BackendAnthropic, model: Inherit, wantHarness: "codex"},
		{name: "claude forces anthropic", in: Inputs{AgentBackend: "local"}, h: "claude", backend: BackendAnthropic, model: Inherit, wantBackend: BackendNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := tt.in
			in.Backends = testInputs().Backends
			if got := in.HarnessResultBackend(tt.h, tt.backend); got != tt.wantBackend {
				t.Errorf("backend = %q, want %q", got, tt.wantBackend)
			}
			if got := in.HarnessResultModel(tt.h, tt.backend, tt.model); got != tt.wantModel {
				t.Errorf("model = %q, want %q", got, tt.wantModel)
			}
			if got := in.ResultHarness(tt.h); got != tt.wantHarness {
				t.Errorf("harness = %q, want %q", got, tt.wantHarness)
			}
		})
	}
}

func TestCheckHarnessModel(t *testing.T) {
	tests := []struct {
		h, model string
		wantErr  bool
	}{
		{"codex", "", false},
		{"codex", Inherit, false},
		{"codex", "gpt-5.5", false},
		{"codex", "opus", true},
		{"codex", "claude-sonnet-4", true},
		{"claude", "opus", false},
		{"pi", "opus", false},
	}
	for _, tt := range tests {
		t.Run(tt.h+"/"+tt.model, func(t *testing.T) {
			if err := CheckHarnessModel(tt.h, tt.model); (err != nil) != tt.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
