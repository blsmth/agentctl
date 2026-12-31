package fleet

import (
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/nick"
	"github.com/blsmth/agentctl/internal/registry"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// LiveNicks returns the nicks held by the live agent windows of every local
// agentctl session on the machine: stored ones, and the ones legacy windows
// derive from their session name (nick.Of). A window counts only while tmux
// lists it, so a record left by a closed window frees its nick. Remote hosts'
// windows never count. Best-effort: when tmux cannot be listed the result is
// empty (a rare collision beats a failed launch). Unlike Load it prunes
// nothing and reads no transcripts.
func LiveNicks() map[string]bool {
	out := map[string]bool{}
	listing, err := listAllFn()
	if err != nil {
		logging.Log("fleet: live nicks: %v", err)
		return out
	}
	entries, err := registry.List()
	if err != nil {
		logging.Log("fleet: live nicks: reading registry: %v", err)
		entries = nil
	}
	for _, e := range MergeSessions(listing.Sessions, entries) {
		if e.Host != "" && e.Host != "local" {
			continue
		}
		wins := listing.Windows[e.SessionName]
		if len(wins) == 0 {
			continue
		}
		recs := allFromFn(windowstate.WindowsDirFor(e.RuntimeDir))
		for _, w := range wins {
			ws, ok := recs[w.ID]
			if !ok {
				continue
			}
			if n := nick.Of(ws.Nick, ws.SessionName); n != "" {
				out[n] = true
			}
		}
	}
	return out
}
