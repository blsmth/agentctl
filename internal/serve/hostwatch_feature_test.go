package serve

import (
	"slices"
	"testing"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/serve/hostwatch"
)

// A serve that follows the paired hosts advertises "hostwatch" (readers
// without one fetch the hosts themselves); one without a watcher does not.
func TestHostWatchFeatureAdvertised(t *testing.T) {
	without := newTestServer(t, config.ServeConfig{})
	if slices.Contains(without.Status().Features, "hostwatch") {
		t.Error("hostwatch advertised without a watcher")
	}
	with := newTestServerWith(t, config.ServeConfig{}, func(o *Options) {
		o.HostWatch = hostwatch.New(hostwatch.Options{StateDir: t.TempDir()})
	})
	if !slices.Contains(with.Status().Features, "hostwatch") {
		t.Errorf("hostwatch not advertised: %v", with.Status().Features)
	}
}
