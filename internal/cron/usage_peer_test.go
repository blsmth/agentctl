package cron

import (
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/ratelimit"
)

// A local reading gone stale (idle machine) plus a fresh peer reading over the
// threshold gates the job; without the peer the stale one lets it run.
func TestUsageGateUsesNewestPeerReading(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	now := time.Now()
	win := func(pct float64) *ratelimit.PushedWindow {
		return &ratelimit.PushedWindow{UsedPercentage: pct, ResetsAt: now.Add(time.Hour).Unix()}
	}
	th := config.CronUsageThresholds{FiveHour: 80}
	if err := ratelimit.SavePushed(&ratelimit.PushedRateLimits{UpdatedAt: now.Add(-3 * time.Hour).Unix(), FiveHour: win(10)}); err != nil {
		t.Fatal(err)
	}
	pr, err := ratelimit.LoadPushed()
	if err != nil {
		t.Fatal(err)
	}
	if over, _ := UsageGate(pr, now, th); over {
		t.Fatal("stale low local reading gated")
	}
	if _, err := ratelimit.StorePeer("homelab", []ratelimit.AccountLimits{{Account: "", Home: true, Limits: ratelimit.PushedRateLimits{UpdatedAt: now.Unix(), FiveHour: win(95)}}}, now); err != nil {
		t.Fatal(err)
	}
	pr, err = ratelimit.LoadPushed()
	if err != nil {
		t.Fatal(err)
	}
	if over, note := UsageGate(pr, now, th); !over {
		t.Errorf("fresh peer reading did not gate (%q)", note)
	}
	// A newer local reading wins over the peer's older one.
	if err := ratelimit.SavePushed(&ratelimit.PushedRateLimits{UpdatedAt: now.Add(time.Minute).Unix(), FiveHour: win(5)}); err != nil {
		t.Fatal(err)
	}
	pr, _ = ratelimit.LoadPushed()
	if over, _ := UsageGate(pr, now.Add(time.Minute), th); over {
		t.Error("an older peer reading overrode a newer local one")
	}
}
