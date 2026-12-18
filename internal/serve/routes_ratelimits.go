package serve

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/ratelimit"
)

// Paths of the usage exchange between this machine and a paired one
// (hosts.RatelimitsPath and hosts.RatelimitsPeerPath).
const (
	ratelimitsPath     = "/v1/ratelimits"
	ratelimitsPeerPath = "/v1/ratelimits/peer"
	// maxPeerBody bounds a POSTed exchange.
	maxPeerBody = 32 << 10
)

// ratelimitsBody is both the GET answer and the POST body.
type ratelimitsBody struct {
	Accounts []ratelimit.AccountLimits `json:"accounts"`
}

// registerRatelimits registers the usage exchange: the 5h/7d numbers Claude
// reported to this machine, so a paired machine gates its cron on the newest
// reading of either.
func (s *Server) registerRatelimits(rt *Router) {
	rt.Feature("ratelimits-exchange")
	rt.Device("GET "+ratelimitsPath, s.handleRatelimits)
	rt.Write("POST "+ratelimitsPeerPath, s.handleRatelimitsPeer)
}

// handleRatelimits answers with this machine's own readings, never what
// peers reported (so two machines cannot echo each other's data back).
func (s *Server) handleRatelimits(w http.ResponseWriter, _ *http.Request) {
	accounts := ratelimit.LocalSnapshot()
	if accounts == nil {
		accounts = []ratelimit.AccountLimits{}
	}
	writeJSON(w, http.StatusOK, ratelimitsBody{Accounts: accounts})
}

// handleRatelimitsPeer stores the readings a paired controller (act scope,
// allow_write) sends, under the controller's name. A phone is refused: only a
// machine has usage to share.
func (s *Server) handleRatelimitsPeer(w http.ResponseWriter, r *http.Request) {
	dev, ok := DeviceFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, codeUnauthorized, "no device")
		return
	}
	if !dev.IsController() {
		writeError(w, http.StatusForbidden, codeForbiddenScope, "this endpoint is for paired controllers only")
		return
	}
	var body ratelimitsBody
	r.Body = http.MaxBytesReader(w, r.Body, maxPeerBody)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, codeBadRequest, `body must be {"accounts": [{"account","home","limits"}]}`)
		return
	}
	n, err := ratelimit.StorePeer(peerLabel(dev.Name), body.Accounts, s.now())
	if err != nil {
		writeError(w, http.StatusBadRequest, codeBadRequest, err.Error())
		return
	}
	logging.Debug("serve: stored %d rate limit readings from %s", n, dev.Name)
	writeJSON(w, http.StatusOK, map[string]int{"stored": n})
}

// peerLabel turns a controller's device name into a peer file label
// (lowercase letters, digits and dashes, starting with a letter).
func peerLabel(name string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(name) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9' && b.Len() > 0, c == '-' && b.Len() > 0:
			b.WriteRune(c)
		case b.Len() > 0:
			b.WriteByte('-')
		}
		if b.Len() >= 31 {
			break
		}
	}
	if out := strings.TrimRight(b.String(), "-"); out != "" {
		return out
	}
	return "peer"
}
