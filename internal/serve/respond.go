package serve

import (
	"encoding/json"
	"net/http"

	"github.com/blsmth/agentctl/internal/logging"
)

// Error codes shared by every handler. The web app switches on these, so
// they are part of the API contract (see docs/design/mobile-web-app.md).
const (
	codeForbiddenSource = "forbidden_source"
	codeUnauthorized    = "unauthorized"
	codeCSRF            = "csrf_required"
	codeWriteDisabled   = "write_disabled"
	codeNotFound        = "not_found"
	codeInternal        = "internal"
	codeBadRequest      = "bad_request"
	codePaneUnavailable = "pane_unavailable"
	// codePhoneOff: phone access is switched off on the laptop (phone.go).
	codePhoneOff = "phone_off"
	// codeForbiddenScope: the controller credential lacks the route's
	// scope, or the route is for phones only (middleware.go).
	codeForbiddenScope = "forbidden_scope"
	// codeWrongKind: a pairing code used on the other kind's endpoint (a
	// controller code on GET /pair, a phone code on the controller pair).
	codeWrongKind = "wrong_kind"

	// Write API (PR4).
	codeDialogChanged      = "dialog_changed"
	codeNotIdle            = "not_idle"
	codeNotClosable        = "not_closable"
	codeTooLarge           = "too_large"
	codeRateLimited        = "rate_limited"
	codeUnsupportedMedia   = "unsupported_media_type"
	codeUnknownProject     = "unknown_project"
	codeUnknownAgent       = "unknown_agent"
	codeActionFailed       = "action_failed"
	codeAlreadyAnswered    = "already_answered"
	codeReplyIsCommand     = "reply_is_command"
	codeUnknownSession     = "unknown_session"
	codeBusy               = "busy"
	codeSessionNotRunning  = "session_not_running"
	codeUnsupportedHarness = "unsupported_harness"
	// codeHarnessNotInstalled: a dispatch asked for a harness whose program
	// is not installed on this machine.
	codeHarnessNotInstalled = "harness_not_installed"
)

// apiError is the JSON body of every error response.
type apiError struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

// writeJSON writes v as JSON with the given status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		logging.Debug("serve: writing response: %v", err)
	}
}

// writeError writes {"error": msg, "code": code} with the given status.
func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, apiError{Error: msg, Code: code})
}

// writeHTML writes an HTML page with the given status.
func writeHTML(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", cspHTML)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
