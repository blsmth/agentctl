package demo

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
)

// RemoteHost is a paired remote host whose fleet the hub and status show.
// Nothing runs on it: the seeder writes a host record (pointing at a closed
// loopback port) and the fleet cache the laptop's serve would keep.
type RemoteHost struct {
	Name string `yaml:"name"`
	// Down marks the host unreachable since DownAgo (e.g. 12m): its rows are
	// the last known ones.
	Down    bool   `yaml:"down"`
	DownAgo string `yaml:"down_ago"`
	// Scopes are the scopes the host granted this machine (default: read
	// only, so a scene shows the actions disabled; add act to enable them).
	Scopes []string `yaml:"scopes"`
	// Groups are the host's projects and their windows.
	Groups []RemoteGroup `yaml:"groups"`
}

// RemoteGroup is one project session on a remote host.
type RemoteGroup struct {
	Project string         `yaml:"project"`
	Windows []RemoteWindow `yaml:"windows"`
}

// RemoteWindow is one agent window on a remote host.
type RemoteWindow struct {
	Agent string `yaml:"agent"`
	State string `yaml:"state"` // working, blocked, idle
	Done  bool   `yaml:"done"`
	Title string `yaml:"title"`
	Recap string `yaml:"recap"`
	Issue int    `yaml:"issue"`
}

// validateHosts checks the scene's remote hosts.
func (s *Scene) validateHosts() []error {
	var errs []error
	seen := map[string]bool{}
	for i, h := range s.Hosts {
		f := fmt.Sprintf("hosts[%d]", i)
		if err := hosts.ValidateName(h.Name); err != nil {
			errs = append(errs, fmt.Errorf("%s.name: %w", f, err))
		}
		if seen[h.Name] {
			errs = append(errs, fmt.Errorf("%s.name: duplicate %q", f, h.Name))
		}
		seen[h.Name] = true
		if h.DownAgo != "" {
			if d, err := time.ParseDuration(h.DownAgo); err != nil || d < 0 {
				errs = append(errs, fmt.Errorf("%s.down_ago: %q is not a duration like 12m", f, h.DownAgo))
			}
		}
		for _, sc := range h.Scopes {
			if !slices.Contains([]string{hosts.ScopeRead, hosts.ScopeAct, hosts.ScopeApprove, hosts.ScopeDispatch}, sc) {
				errs = append(errs, fmt.Errorf("%s.scopes: unknown scope %q", f, sc))
			}
		}
		for j, g := range h.Groups {
			if g.Project == "" {
				errs = append(errs, fmt.Errorf("%s.groups[%d].project: required", f, j))
			}
			for k, w := range g.Windows {
				switch w.State {
				case "working", "blocked", "idle":
				default:
					errs = append(errs, fmt.Errorf("%s.groups[%d].windows[%d].state: %q is not working, blocked or idle", f, j, k, w.State))
				}
				if w.Agent == "" {
					errs = append(errs, errors.New(f+": window agent required"))
				}
			}
		}
	}
	return errs
}

// writeHosts writes a host record and a fleet cache per remote host. A live
// host's cache is stamped a day ahead so it stays fresh for the whole scene
// (there is no host to refresh it); a down one has its last attempt stamped
// ahead too, so no reader retries the dead port and moves the down time.
func writeHosts(l Layout, s *Scene, now time.Time) error {
	stateDir := filepath.Join(l.StateHome(), "agentctl")
	store := hosts.NewStore(stateDir)
	for _, h := range s.Hosts {
		scopes := h.Scopes
		if len(scopes) == 0 {
			scopes = []string{hosts.ScopeRead}
		}
		rec := hosts.Host{Name: h.Name, URL: "https://127.0.0.1:9", ControllerID: "demo-laptop", Token: "demo",
			Scopes: scopes, PairedAt: now.Add(-24 * time.Hour)}
		if err := store.Save(rec); err != nil {
			return fmt.Errorf("host %s: %w", h.Name, err)
		}
		c := hosts.FleetCache{FetchedAt: now.Add(24 * time.Hour), Connected: true, PairedAt: rec.PairedAt}
		if h.Down {
			ago, _ := time.ParseDuration(h.DownAgo)
			c = hosts.FleetCache{FetchedAt: now.Add(-ago), CheckedAt: now.Add(24 * time.Hour), DisconnectedAt: now.Add(-ago),
				Error: "dial tcp 192.168.1.40:8443: connect: connection refused", PairedAt: rec.PairedAt}
		}
		for gi, g := range h.Groups {
			session := "agentctl-" + g.Project
			cg := hosts.Group{Session: session, Project: g.Project, Dir: "/home/demo/code/" + g.Project, Key: "/home/demo/code/" + g.Project}
			for wi, w := range g.Windows {
				win := fleet.Window{Session: session, Project: g.Project, WindowID: fmt.Sprintf("@%d", 10*(gi+1)+wi), WindowIndex: wi,
					Agent: w.Agent, State: w.State, Done: w.Done, Mode: "dispatch", Issue: w.Issue,
					Recap: w.Recap, RecapSource: "summary", Title: w.Title, Label: w.Title,
					Handle:     fmt.Sprintf("%x", 0xa3f0+16*gi+wi),
					StateSince: now.Add(-time.Duration(3*(wi+1)) * time.Minute).UTC().Format(time.RFC3339)}
				if w.Recap == "" {
					win.Recap, win.RecapSource = w.Title, "task"
				}
				cg.Windows = append(cg.Windows, win)
			}
			cg.Rollup = rollupName(cg.Windows)
			c.Groups = append(c.Groups, cg)
		}
		if err := hosts.WriteCache(stateDir, h.Name, c); err != nil {
			return err
		}
	}
	return nil
}

// rollupName is a remote group's rollup.
func rollupName(ws []fleet.Window) string {
	r := fleet.RollupIdle
	for _, w := range ws {
		switch {
		case w.State == "blocked":
			r = min(r, fleet.RollupBlocked)
		case w.State == "working":
			r = min(r, fleet.RollupWorking)
		case w.Done:
			r = min(r, fleet.RollupDone)
		}
	}
	return r.String()
}
