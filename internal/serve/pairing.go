package serve

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base32"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/blsmth/agentctl/internal/logging"
)

// PairingWindow is how long `agentctl serve pair` keeps pairing open.
const PairingWindow = 5 * time.Minute

// maxControllerName bounds the name a controller asks for when pairing.
const maxControllerName = 64

// pairing holds at most one outstanding one-time pairing code, for a phone
// (scopes nil) or a controller (scopes set). Both kinds share the one code:
// opening either replaces the other.
type pairing struct {
	mu      sync.Mutex
	code    string
	name    string
	scopes  []string
	expires time.Time
}

// open replaces any outstanding code with a fresh 128-bit phone code valid
// until now+PairingWindow.
func (p *pairing) open(name string, now time.Time) (code string, expires time.Time, err error) {
	return p.openKind(name, nil, now)
}

// openKind is open for a phone (scopes nil) or a controller with scopes.
func (p *pairing) openKind(name string, scopes []string, now time.Time) (code string, expires time.Time, err error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", time.Time{}, fmt.Errorf("generating pairing code: %w", err)
	}
	code = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.code, p.name, p.scopes, p.expires = code, name, slices.Clone(scopes), now.Add(PairingWindow)
	return code, p.expires, nil
}

// consume validates a phone code in constant time and invalidates it, so
// each code pairs exactly one device. It returns the device name requested
// with `serve pair --name`. A controller code is refused (and kept).
func (p *pairing) consume(code string, now time.Time) (name string, ok bool) {
	name, _, res := p.consumeKind(code, false, now)
	return name, res == pairOK
}

// pairResult is consumeKind's verdict.
type pairResult int

const (
	pairOK pairResult = iota
	// pairInvalid: no code open, wrong, used or expired.
	pairInvalid
	// pairWrongKind: the right code, but for the other kind of device. The
	// code stays open for the endpoint it was meant for.
	pairWrongKind
)

// consumeKind validates code in constant time for a controller or a phone
// and, when it matches and is of that kind, invalidates it. It returns the
// requested name and, for a controller, its scopes.
func (p *pairing) consumeKind(code string, controller bool, now time.Time) (name string, scopes []string, res pairResult) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.code == "" || code == "" {
		return "", nil, pairInvalid
	}
	if !now.Before(p.expires) {
		p.code, p.name, p.scopes = "", "", nil
		return "", nil, pairInvalid
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(p.code)) != 1 {
		return "", nil, pairInvalid
	}
	if (len(p.scopes) > 0) != controller {
		return "", nil, pairWrongKind
	}
	name, scopes = p.name, p.scopes
	p.code, p.name, p.scopes = "", "", nil
	return name, scopes, pairOK
}

// close discards any outstanding code.
func (p *pairing) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.code, p.name, p.scopes = "", "", nil
}

// active reports whether a code is outstanding and unexpired.
func (p *pairing) active(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.code != "" && now.Before(p.expires)
}

// handlePair is GET /pair?code=…: on a valid code it creates a device, sets
// its cookie and sends the browser to "/". A controller code is refused: a
// controller pairs through POST /v1/controllers/pair.
//
// The hand-off to "/" is a same-origin meta refresh rather than a 3xx: the
// phone usually arrives here from the camera's QR scanner, and a
// SameSite=Strict cookie set during a navigation that began off-site is not
// sent on a redirect within that same navigation, which would land the
// freshly paired phone on the "not paired" page.
func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	if s.phone.Off() {
		writePhoneOff(w, r)
		return
	}
	now := s.now()
	name, _, res := s.pairing.consumeKind(r.URL.Query().Get("code"), false, now)
	if res != pairOK {
		if res == pairWrongKind {
			logging.Warn("serve: pairing rejected from %s (a controller code used on /pair)", r.RemoteAddr)
		} else {
			logging.Warn("serve: pairing rejected from %s (invalid, used or expired code)", r.RemoteAddr)
		}
		writeHTML(w, http.StatusForbidden, pagePairFailed)
		return
	}
	dev, token, err := s.devices.Add(name, now)
	if err != nil {
		logging.Error("serve: pairing: %v", err)
		writeError(w, http.StatusInternalServerError, codeInternal, "could not store the device")
		return
	}
	logging.Log("serve: paired device %s (%s) from %s", dev.ID, dev.Name, r.RemoteAddr)
	http.SetCookie(w, deviceCookie(token))
	writeHTML(w, http.StatusOK, pagePaired)
}

// controllerPairRequest is the POST /v1/controllers/pair body.
type controllerPairRequest struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// ControllerPairResponse is the POST /v1/controllers/pair answer. Token is
// the controller's Bearer credential; the host keeps only its hash.
type ControllerPairResponse struct {
	ControllerID string   `json:"controller_id"`
	Token        string   `json:"token"`
	Scopes       []string `json:"scopes"`
	Version      string   `json:"version"`
	Features     []string `json:"features"`
}

// handleControllerPair is POST /v1/controllers/pair {code, name}: on a valid
// controller code it creates a controller with the scopes `serve pair
// --controller` chose and returns its token. A phone code is refused (and
// stays open for the phone). The name from `serve pair --name` wins over the
// one in the body. Phone-off does not apply: it is about the phone app.
func (s *Server) handleControllerPair(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, codeTooLarge, "request body too large")
		return
	}
	var in controllerPairRequest
	if err := decodeStrict(body, &in); err != nil {
		writeError(w, http.StatusBadRequest, codeBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	now := s.now()
	name, scopes, res := s.pairing.consumeKind(in.Code, true, now)
	switch res {
	case pairWrongKind:
		logging.Warn("serve: controller pairing rejected from %s (a phone code)", r.RemoteAddr)
		writeError(w, http.StatusForbidden, codeWrongKind, "this is a phone pairing code: open it on the phone, or run `agentctl serve pair --controller`")
		return
	case pairInvalid:
		logging.Warn("serve: controller pairing rejected from %s (invalid, used or expired code)", r.RemoteAddr)
		writeError(w, http.StatusForbidden, codeUnauthorized, "invalid, used or expired pairing code")
		return
	}
	if name == "" {
		name = cleanDeviceName(in.Name)
	}
	dev, token, err := s.devices.AddController(name, scopes, now)
	if err != nil {
		logging.Error("serve: controller pairing: %v", err)
		writeError(w, http.StatusInternalServerError, codeInternal, "could not store the controller")
		return
	}
	logging.Log("serve: paired controller %s (%s, scopes %s) from %s", dev.ID, dev.Name, strings.Join(dev.Scopes, ","), r.RemoteAddr)
	writeJSON(w, http.StatusOK, ControllerPairResponse{
		ControllerID: dev.ID,
		Token:        token,
		Scopes:       dev.Scopes,
		Version:      s.opts.Version,
		Features:     s.router.Features(),
	})
}

// handleControllerSelf is DELETE /v1/controllers/self: a controller revokes
// its own credential (any scope). A phone is refused: it is unpaired with
// `serve devices rm` on this machine.
func (s *Server) handleControllerSelf(w http.ResponseWriter, r *http.Request) {
	d, _ := DeviceFrom(r.Context())
	if !d.IsController() {
		writeError(w, http.StatusForbidden, codeForbiddenScope, "only a controller can revoke itself")
		return
	}
	a := s.auditFor(r, d, "controller-revoke")
	if _, err := s.devices.Remove(d.ID); err != nil {
		logging.Error("serve: controller self-revoke: %v", err)
		a.Result = codeInternal
		s.recordAudit(a)
		writeError(w, http.StatusInternalServerError, codeInternal, "could not revoke the controller")
		return
	}
	a.Result = "ok"
	s.recordAudit(a)
	logging.Log("serve: controller %s (%s) revoked itself", d.ID, d.Name)
	writeJSON(w, http.StatusOK, okBody)
}

// registerControllers registers controller pairing and self-revocation.
func (s *Server) registerControllers(rt *Router) {
	rt.Feature("controller-v1")
	rt.Public("POST /v1/controllers/pair", s.handleControllerPair)
	rt.Self("DELETE /v1/controllers/self", s.handleControllerSelf)
}

// cleanDeviceName drops control and format characters from a name a client
// sent and bounds its length.
func cleanDeviceName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if r := []rune(name); len(r) > maxControllerName {
		name = string(r[:maxControllerName])
	}
	return name
}

// deviceCookie builds the long-lived device cookie.
func deviceCookie(token string) *http.Cookie {
	return &http.Cookie{
		Name:     DeviceCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   int((365 * 24 * time.Hour).Seconds()),
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	}
}
