package dispatch

import "math/rand/v2"

// randomWords returns a random "<adjective>-<noun>" pair. A var so tests can
// pin it.
var randomWords = func() string {
	return sessionAdjectives[rand.IntN(len(sessionAdjectives))] + "-" + sessionNouns[rand.IntN(len(sessionNouns))]
}

// SetRandomWordsForTest replaces the word generator and returns a restore func.
func SetRandomWordsForTest(f func() string) (restore func()) {
	old := randomWords
	randomWords = f
	return func() { randomWords = old }
}

var sessionAdjectives = []string{
	"amber", "bold", "brave", "bright", "brisk", "calm", "clever", "cosmic", "crisp", "curious",
	"daring", "eager", "early", "fancy", "fuzzy", "gentle", "giant", "glad", "golden", "happy",
	"humble", "jolly", "keen", "kind", "lively", "lucky", "merry", "mighty", "misty", "nimble",
	"noble", "patient", "plucky", "polite", "proud", "quick", "quiet", "rapid", "royal", "shiny",
	"silent", "smooth", "snappy", "sunny", "swift", "tidy", "vivid", "warm", "witty", "zesty",
}

var sessionNouns = []string{
	"acorn", "badger", "beacon", "birch", "breeze", "brook", "canyon", "cedar", "cloud", "comet",
	"coral", "crane", "daisy", "dune", "eagle", "ember", "falcon", "fern", "finch", "forest",
	"glacier", "harbor", "heron", "island", "juniper", "kettle", "lantern", "lark", "maple", "meadow",
	"otter", "owl", "panda", "pebble", "pine", "pond", "quail", "raven", "river", "robin",
	"sparrow", "spruce", "summit", "thistle", "tulip", "valley", "willow", "wren", "yarrow", "zephyr",
}
