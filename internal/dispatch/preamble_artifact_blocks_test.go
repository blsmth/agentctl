package dispatch

import (
	"strings"
	"testing"
)

// pi and Codex have no skills, so the preamble is their only way to learn
// where the artifact spec format lives.
func TestNoSkillsPreambleNamesArtifactBlocks(t *testing.T) {
	for _, role := range []Role{RoleWorker, RoleOrchestrator} {
		if p := preambleForHarness(role, false); !strings.Contains(p, "agentctl artifact blocks") {
			t.Errorf("%s no-messaging preamble does not mention `artifact blocks`", role)
		}
	}
}
