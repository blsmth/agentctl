// Package nick is an agent window's short human name ("proud-raven"): an
// <adjective>-<noun> pair from fixed word lists, picked once per launch so
// it is unique among the live windows on the machine, and kept for the
// window's life.
//
// A nick is a handle for people (and agents talking about each other), not
// identity: the tmux window and pane IDs stay the identity, and parent/child
// linkage stays spawned_by plus spawned_by_session.
package nick

import (
	"math/rand/v2"
	"slices"
	"strings"
)

// Env carries the chosen nick from a launcher to tmux.LaunchAgent, which
// records it in windowstate.
const Env = "AGENTCTL_NICK"

// maxRandomTries is how many random picks Pick makes before scanning the
// pairs in order for a free one.
const maxRandomTries = 20

// random returns a random "<adjective>-<noun>" pair. A var so tests can pin
// it (SetRandomForTest).
var random = func() string {
	return adjectives[rand.IntN(len(adjectives))] + "-" + nouns[rand.IntN(len(nouns))]
}

// Random returns a random "<adjective>-<noun>" pair, not checked against
// anything.
func Random() string { return random() }

// SetRandomForTest replaces the random generator and returns a restore func.
func SetRandomForTest(f func() string) (restore func()) {
	old := random
	random = f
	return func() { random = old }
}

// Pick returns a nick not in taken: up to maxRandomTries random picks, then
// the first free pair in word-list order. With every pair taken (2500 live
// windows) it returns a random one anyway. taken may be nil.
func Pick(taken map[string]bool) string {
	for range maxRandomTries {
		if n := random(); !taken[n] {
			return n
		}
	}
	for _, a := range adjectives {
		for _, n := range nouns {
			if p := a + "-" + n; !taken[p] {
				return p
			}
		}
	}
	return random()
}

// Valid reports whether s is an <adjective>-<noun> pair from the word lists.
func Valid(s string) bool {
	a, n, ok := strings.Cut(s, "-")
	return ok && slices.Contains(adjectives, a) && slices.Contains(nouns, n)
}

// Derive returns the nick a session name ends in (its last two
// "-"-separated segments, when they are a valid pair), else "". It covers
// windows launched before nicks were stored: their -n name already ended in
// the random pair.
func Derive(sessionName string) string {
	parts := strings.Split(sessionName, "-")
	if len(parts) < 3 {
		return ""
	}
	if p := parts[len(parts)-2] + "-" + parts[len(parts)-1]; Valid(p) {
		return p
	}
	return ""
}

// Of is a window's effective nick: the stored one, else the one derived from
// its session name ("" when neither).
func Of(stored, sessionName string) string {
	if stored != "" {
		return stored
	}
	return Derive(sessionName)
}

var adjectives = []string{
	"amber", "bold", "brave", "bright", "brisk", "calm", "clever", "cosmic", "crisp", "curious",
	"daring", "eager", "early", "fancy", "fuzzy", "gentle", "giant", "glad", "golden", "happy",
	"humble", "jolly", "keen", "kind", "lively", "lucky", "merry", "mighty", "misty", "nimble",
	"noble", "patient", "plucky", "polite", "proud", "quick", "quiet", "rapid", "royal", "shiny",
	"silent", "smooth", "snappy", "sunny", "swift", "tidy", "vivid", "warm", "witty", "zesty",
}

var nouns = []string{
	"acorn", "badger", "beacon", "birch", "breeze", "brook", "canyon", "cedar", "cloud", "comet",
	"coral", "crane", "daisy", "dune", "eagle", "ember", "falcon", "fern", "finch", "forest",
	"glacier", "harbor", "heron", "island", "juniper", "kettle", "lantern", "lark", "maple", "meadow",
	"otter", "owl", "panda", "pebble", "pine", "pond", "quail", "raven", "river", "robin",
	"sparrow", "spruce", "summit", "thistle", "tulip", "valley", "willow", "wren", "yarrow", "zephyr",
}
