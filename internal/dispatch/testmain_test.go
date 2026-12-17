package dispatch

import (
	"errors"
	"testing"

	"github.com/blsmth/agentctl/internal/launchwatch"
	"github.com/blsmth/agentctl/internal/testenv"
)

// TestMain isolates the tests from the live home dir, Claude config dirs,
// agentctl runtime dir and tmux server.
func TestMain(m *testing.M) {
	// Launch paths must never spawn a real launch watcher.
	launchwatch.SetSpawnForTest(func(string) error { return nil })
	// Launch tests build orchestrator preambles that look up the repo with
	// gh; keep them off the host's gh and the network.
	ghRunner = func(string, string, ...string) ([]byte, error) { return nil, errors.New("gh disabled in tests") }
	testenv.Main(m)
}
