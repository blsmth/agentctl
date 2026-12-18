package ratelimit

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/config"
)

func peerEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	return dir
}

func lim(at time.Time, pct float64) PushedRateLimits {
	return PushedRateLimits{UpdatedAt: at.Unix(), FiveHour: &PushedWindow{UsedPercentage: pct, ResetsAt: at.Add(time.Hour).Unix()}}
}

func TestNewestWins(t *testing.T) {
	peerEnv(t)
	now := time.Now()
	tests := []struct {
		name      string
		own       *PushedRateLimits
		peer      *PushedRateLimits
		wantPct   float64
		wantHost  string
		wantNoned bool
	}{
		{"peer newer", ptr(lim(now.Add(-time.Hour), 10)), ptr(lim(now, 90)), 90, "homelab", false},
		{"local newer", ptr(lim(now, 10)), ptr(lim(now.Add(-time.Hour), 90)), 10, "", false},
		{"tie goes local", ptr(lim(now, 10)), ptr(lim(now, 90)), 10, "", false},
		{"no local", nil, ptr(lim(now, 90)), 90, "homelab", false},
		{"no peer", ptr(lim(now, 10)), nil, 10, "", false},
		{"nothing", nil, nil, 0, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			peerEnv(t)
			if tt.own != nil {
				if err := SavePushedFor("acct", tt.own); err != nil {
					t.Fatal(err)
				}
			}
			if tt.peer != nil {
				if n, err := StorePeer("homelab", []AccountLimits{{Account: "acct", Limits: *tt.peer}}, now); err != nil {
					t.Fatal(err)
				} else if n != 0 {
					t.Fatalf("stored %d for an account this machine lacks", n)
				}
				writeTestPeer(t, "acct", "homelab", tt.peer)
			}
			r, err := Newest("acct", false, now)
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantNoned {
				if r.Limits != nil {
					t.Fatalf("got %+v", r.Limits)
				}
				return
			}
			if r.Limits.FiveHour.UsedPercentage != tt.wantPct || r.Host != tt.wantHost {
				t.Errorf("got %v from %q, want %v from %q", r.Limits.FiveHour.UsedPercentage, r.Host, tt.wantPct, tt.wantHost)
			}
			if tt.wantHost != "" && r.Limits.Source != "@"+tt.wantHost {
				t.Errorf("Source = %q", r.Limits.Source)
			}
			// LoadPushedFor is the same answer.
			pr, _ := LoadPushedFor("acct", false)
			if pr.FiveHour.UsedPercentage != tt.wantPct {
				t.Errorf("LoadPushedFor = %v", pr.FiveHour.UsedPercentage)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

// writeTestPeer writes a peer file for an account this machine has not
// configured by name (StorePeer maps by configured account).
func writeTestPeer(t *testing.T, account, host string, pr *PushedRateLimits) {
	t.Helper()
	path, err := peerPath(account, host)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeJSON0600(path, pr); err != nil {
		t.Fatal(err)
	}
}

func TestStorePeerMapsAccountsAndIsPrivate(t *testing.T) {
	home := peerEnv(t)
	cfg := `{"accounts":{"work":{"config_dir":"~/.claude-work"},"personal":{"config_dir":"~/.claude"}},"default_account":"work"}`
	cp := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cp, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	config.SetConfigPathForTest(cp)
	t.Cleanup(func() { config.SetConfigPathForTest("") })
	_ = home
	now := time.Now()
	in := []AccountLimits{
		{Account: "work", Limits: lim(now, 40)},
		{Account: "", Limits: lim(now, 70)},                   // the host's unnamed account = our home (personal)
		{Account: "stranger", Limits: lim(now, 99)},           // no counterpart
		{Account: "work", Limits: lim(now.Add(time.Hour), 1)}, // future: refused
		{Account: "work", Limits: PushedRateLimits{UpdatedAt: now.Unix(), FiveHour: &PushedWindow{UsedPercentage: 400}}},
	}
	n, err := StorePeer("homelab", in, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("stored %d, want 2", n)
	}
	dir, _ := config.StateDir()
	for _, name := range []string{"ratelimits-work@homelab.json", "ratelimits-personal@homelab.json"} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v, want 0600", name, fi.Mode().Perm())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "ratelimits-stranger@homelab.json")); err == nil {
		t.Error("unmatched account was stored")
	}
	if r, _ := Newest("personal", true, now); r.Limits == nil || r.Limits.FiveHour.UsedPercentage != 70 {
		t.Errorf("home account reading = %+v", r)
	}
}

func TestStorePeerRejects(t *testing.T) {
	peerEnv(t)
	now := time.Now()
	if _, err := StorePeer("../x", nil, now); err == nil {
		t.Error("bad host accepted")
	}
	if _, err := StorePeer("homelab", make([]AccountLimits, MaxPeerAccounts+1), now); err == nil {
		t.Error("too many accounts accepted")
	}
}

func TestLocalSnapshotIgnoresPeers(t *testing.T) {
	peerEnv(t)
	now := time.Now()
	writeTestPeer(t, "", "homelab", ptr(lim(now, 90)))
	if got := LocalSnapshot(); len(got) != 0 {
		t.Errorf("snapshot echoed a peer: %+v", got)
	}
	if err := SavePushedFor("", ptr(lim(now, 5))); err != nil {
		t.Fatal(err)
	}
	if got := LocalSnapshot(); len(got) != 1 || got[0].Limits.FiveHour.UsedPercentage != 5 {
		t.Errorf("snapshot = %+v", got)
	}
}

// A home fallback must not overwrite the reading of an account another entry
// matched by name, whatever order the sender lists them in.
func TestStorePeerHomeFallbackNeverOverwritesNameMatch(t *testing.T) {
	peerEnv(t)
	cp := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cp, []byte(`{"accounts":{"work":{"config_dir":"~/.claude"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	config.SetConfigPathForTest(cp)
	t.Cleanup(func() { config.SetConfigPathForTest("") })
	now := time.Now()
	for _, in := range [][]AccountLimits{
		{{Account: "work", Limits: lim(now, 40)}, {Account: "zeta", Home: true, Limits: lim(now, 95)}},
		{{Account: "zeta", Home: true, Limits: lim(now, 95)}, {Account: "work", Limits: lim(now, 40)}},
	} {
		if _, err := StorePeer("laptop", in, now); err != nil {
			t.Fatal(err)
		}
		if r, _ := Newest("work", true, now); r.Limits == nil || r.Limits.FiveHour.UsedPercentage != 40 {
			t.Errorf("work = %+v, want 40", r.Limits)
		}
	}
}

func TestStorePeerClampsFutureUpdatedAt(t *testing.T) {
	peerEnv(t)
	now := time.Now()
	if _, err := StorePeer("laptop", []AccountLimits{{Account: "", Limits: lim(now.Add(3*time.Minute), 50)}}, now); err != nil {
		t.Fatal(err)
	}
	if r, _ := Newest("", false, now); r.Limits == nil || r.Limits.UpdatedAt > now.Unix() {
		t.Errorf("UpdatedAt not clamped: %+v", r.Limits)
	}
}
