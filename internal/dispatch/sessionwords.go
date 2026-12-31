package dispatch

import "github.com/blsmth/agentctl/internal/nick"

// randomWords returns a random "<adjective>-<noun>" pair (nick.Random).
func randomWords() string { return nick.Random() }

// SetRandomWordsForTest replaces the word generator (nick.SetRandomForTest)
// and returns a restore func.
func SetRandomWordsForTest(f func() string) (restore func()) {
	return nick.SetRandomForTest(f)
}
