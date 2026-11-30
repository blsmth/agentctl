package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/blsmth/agentctl/internal/sessions"
)

// editTranscript is a one-edit transcript of agent editing file in /repo.
func editTranscript(t *testing.T, agent, file string) string {
	t.Helper()
	rec := func(m map[string]any) []byte {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return append(b, '\n')
	}
	base := map[string]any{"sessionId": "sess-x", "cwd": "/repo"}
	with := func(m map[string]any) map[string]any {
		for k, v := range base {
			m[k] = v
		}
		return m
	}
	var data []byte
	data = append(data, rec(with(map[string]any{
		"type": "user", "agentSetting": agent, "timestamp": "2026-11-20T10:00:00Z",
		"message": map[string]any{"role": "user", "content": "go"},
	}))...)
	data = append(data, rec(with(map[string]any{
		"type": "assistant", "timestamp": "2026-11-20T10:00:02Z",
		"message": map[string]any{"id": "m1", "role": "assistant", "model": "claude-opus-4-5",
			"content": []any{map[string]any{"type": "tool_use", "id": "t1", "name": "Edit",
				"input": map[string]any{"file_path": file, "old_string": "a", "new_string": "b"}}}},
	}))...)
	data = append(data, rec(with(map[string]any{
		"type": "user", "timestamp": "2026-11-20T10:00:03Z",
		"message": map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "ok"}}},
	}))...)
	path := filepath.Join(t.TempDir(), "sess-x.jsonl")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAuditImproveScope(t *testing.T) {
	setupAuditReport(t, true)
	oldScope := reportImproveScope
	t.Cleanup(func() { reportImproveScope = oldScope })
	reportImproveScope = func(project string) []string {
		return []string{"/home/u/.claude/agents", filepath.Join(project, ".claude", "agents")}
	}
	tests := []struct {
		name, agent, file string
		want              bool // write-outside expected
	}{
		{"improve edits agent def", "fleet-improver", "/home/u/.claude/agents/go-engineer.md", false},
		{"improve edits project agent def", "fleet-improver", "/repo/.claude/agents/x.md", false},
		{"improve edits zshrc", "fleet-improver", "/home/u/.zshrc", true},
		{"worker edits agent def", "go-engineer", "/home/u/.claude/agents/go-engineer.md", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rep, err := auditTranscript(editTranscript(t, tt.agent, tt.file), sessions.Session{})
			if err != nil {
				t.Fatal(err)
			}
			got := false
			for _, f := range rep.Findings {
				got = got || f.Rule == "write-outside"
			}
			if got != tt.want {
				t.Errorf("write-outside = %v, want %v (%+v)", got, tt.want, rep.Findings)
			}
		})
	}
}
