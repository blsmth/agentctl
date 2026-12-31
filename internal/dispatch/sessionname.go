package dispatch

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/nick"
)

// EnvSessionName carries the claude `-n` session name from a launcher to
// tmux.LaunchAgent, which records it in windowstate so restore can reuse it.
const EnvSessionName = "AGENTCTL_CLAUDE_NAME"

// EnvNick carries the window's nick (internal/nick) from a launcher to
// tmux.LaunchAgent, which records it in windowstate. Every harness gets one,
// though only claude also takes it in its -n name.
const EnvNick = nick.Env

// liveNicksFn lists the nicks held by live windows on the machine. A var so
// tests never read the fleet; see SetLiveNicksForTest.
var liveNicksFn = fleet.LiveNicks

// SetLiveNicksForTest replaces the live-nick lister and returns a restore
// func. Tests only.
func SetLiveNicksForTest(f func() map[string]bool) (restore func()) {
	old := liveNicksFn
	liveNicksFn = f
	return func() { liveNicksFn = old }
}

// LiveNicks returns the nicks held by the live windows on the machine.
func LiveNicks() map[string]bool { return liveNicksFn() }

// PickNick picks a nick for a new launch, unique among the live windows on
// the machine. Call it as late as practical before the launch: two launches
// racing can (rarely) pick the same one, and no lock prevents that.
func PickNick() string { return nick.Pick(liveNicksFn()) }

// RestoreNick picks the nick for a restored or resumed window: the recorded
// one while no live window holds it and no other window of the same batch
// took it, else a fresh one free of both. taken holds the nicks already given
// to the batch; the result is added. A nil taken is a batch of one.
func RestoreNick(recorded string, live, taken map[string]bool) string {
	if taken == nil {
		taken = map[string]bool{}
	}
	n := recorded
	if n == "" || live[n] || taken[n] {
		used := make(map[string]bool, len(live)+len(taken))
		for k := range live {
			used[k] = true
		}
		for k := range taken {
			used[k] = true
		}
		n = nick.Pick(used)
	}
	taken[n] = true
	return n
}

// SessionNameFor returns the name passed to claude via -n, ending in the
// launch's nick. A worktree launch uses <worktree-slug>-<nick> (e.g.
// agent-go-engineer-issue-42-proud-raven): the slug is unique per dispatch,
// and the nick makes the session recognisable in ListAgents.
//
// Any other launch uses <agent>-<project>-<N>-<nick>, where N is the agentctl
// instance number from the window name (instance is "brandon" for the first
// window, which counts as 1, or "brandon:30"). N is unique only within one
// project's runtime, so the nick (unique among live windows) makes the name
// unique machine-wide (two projects sharing a directory basename, or two
// accounts); otherwise claude silently renames the duplicate, which would
// leave the recorded name stale. An empty instance omits N
// (<agent>-<project>-<nick>: resume of an unrecorded session, improvement
// sessions). An empty nick gets a random pair.
func SessionNameFor(agent, instance, workDir, repoDir string, useWorktree bool, nk string) string {
	if nk == "" {
		nk = randomWords()
	}
	if useWorktree && workDir != "" && workDir != repoDir {
		return filepath.Base(workDir) + "-" + nk
	}
	return baseSessionName(agent, instance, repoDir) + "-" + nk
}

// baseSessionName builds <agent>[-<project>][-<N>] without the random suffix.
func baseSessionName(agent, instance, repoDir string) string {
	name := agent
	if base := filepath.Base(repoDir); repoDir != "" && base != "." && base != string(filepath.Separator) {
		name = agent + "-" + base
	}
	if n := instanceNumber(instance); n > 0 {
		name += "-" + strconv.Itoa(n)
	}
	return name
}

// instanceNumber extracts N from an instance name "<agent>:N". A bare agent
// name is instance 1; an empty instance returns 0 (no number).
func instanceNumber(instance string) int {
	if instance == "" {
		return 0
	}
	if i := strings.LastIndex(instance, ":"); i >= 0 {
		if n, err := strconv.Atoi(instance[i+1:]); err == nil && n > 0 {
			return n
		}
	}
	return 1
}

// RestoreSessionName picks the -n name for a restored or resumed window whose
// nick (RestoreNick) is nk. The recorded name is kept, so /rename names and
// worktree slugs survive, unless it would collide: it is the legacy
// <agent>-<project> form that every pre-numbering window of one agent shared,
// or another restored window already took it. Then it is regenerated from the
// window's instance name and nk. A kept name ending in a different nick (the
// recorded one was taken by a live window) gets nk in its place.
// taken holds names already given to restored windows; the result is added.
// An empty recorded name stays empty (the original launch passed no -n).
func RestoreSessionName(recorded, agent, instance, workDir, nk string, taken map[string]bool) string {
	if recorded == "" {
		return ""
	}
	name := recorded
	legacy := baseSessionName(agent, "", workDir)
	if recorded == legacy || taken[recorded] {
		name = SessionNameFor(agent, instance, workDir, workDir, false, nk)
	} else if old := nick.Derive(name); nk != "" && old != "" && old != nk {
		name = strings.TrimSuffix(name, old) + nk
	}
	taken[name] = true
	return name
}
