package serve

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/blsmth/agentctl/internal/artifacts"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/sessions"
)

// The artifacts API: list and read the agent-published artifacts of
// internal/artifacts, pin, rename or delete them (one or many), and serve
// their content under /a/<id>/<rev>/<path> in a sandboxed, opaque origin
// (artifact_content.go). `agentctl artifact` is the only writer of content;
// the phone can only pin, edit the title and description, and delete.

// artifactRevView is one revision with the URL of its content.
type artifactRevView struct {
	artifacts.Revision
	RawURL string `json:"raw_url"`
}

// artifactView is an artifact as /v1/artifacts serves it: its metadata, the
// viewer route (url) and the capability URL of the latest revision's entry
// (raw_url): the direct URL for a capability id, else minted for the
// requesting device; each revision has its own.
type artifactView struct {
	artifacts.Meta
	Revs     []artifactRevView `json:"revs"`
	Latest   int               `json:"latest"`
	RevCount int               `json:"rev_count"`
	URL      string            `json:"url"`
	RawURL   string            `json:"raw_url"`
	// CommentCount is len(Comments); the list omits the comments themselves.
	CommentCount int `json:"comment_count"`
	// Size is the bytes stored across every revision; LatestSize is the
	// latest revision's alone.
	Size       int64 `json:"size"`
	LatestSize int64 `json:"latest_size"`
}

// artifactViewerURL is the web app route of an artifact.
func artifactViewerURL(id string) string { return "/#/artifacts/" + url.PathEscape(id) }

// artifactRawURL is the URL of revision rev's entry the viewer frames: the
// direct /a/<id>/<n>/ for a capability id (no token needed, it never
// expires), the device's token URL for a legacy id.
func (s *Server) artifactRawURL(id string, rev int, device string) string {
	if artifacts.CapabilityID(id) {
		return artifactDirectURL(id, strconv.Itoa(rev), "")
	}
	return artifactTokenURL(s.mintArtifactToken(id, rev, device), id, rev, "")
}

// viewOfArtifact builds the view with capability URLs for device.
func (s *Server) viewOfArtifact(m artifacts.Meta, device string) artifactView {
	v := artifactView{
		Meta: m, Latest: m.Latest(), RevCount: len(m.Revs),
		URL: artifactViewerURL(m.ID), CommentCount: len(m.Comments),
		Revs: make([]artifactRevView, 0, len(m.Revs)),
	}
	for _, r := range m.Revs {
		u := s.artifactRawURL(m.ID, r.N, device)
		v.Revs = append(v.Revs, artifactRevView{Revision: r, RawURL: u})
		v.Size += r.Size
		if r.N == v.Latest {
			v.RawURL = u
			v.LatestSize = r.Size
		}
	}
	return v
}

func (s *Server) registerArtifacts(rt *Router) {
	rt.Feature("artifacts")
	rt.Device("GET /v1/artifacts", s.handleArtifacts)
	rt.Device("GET /v1/artifacts/{id}", s.handleArtifact)
	// Device, never Public: a render launches a headless browser, so a bare
	// capability link must not be able to trigger one.
	rt.Device("GET /v1/artifacts/{id}/pdf", pdfDeadline(s.handleArtifactPDF))
	// Literal segments ("delete", "order") are more specific than {id}, and
	// neither is a valid artifact id, so the patterns never overlap.
	rt.Write("POST /v1/artifacts/delete", writeRoute(s, "artifact-delete", s.handleArtifactBulkDelete))
	rt.Write("POST /v1/artifacts/order", writeRoute(s, "artifact-order", s.handleArtifactOrder))
	rt.Write("DELETE /v1/artifacts/{id}", writeRoute(s, "artifact-delete", s.handleArtifactDelete))
	rt.Write("PATCH /v1/artifacts/{id}", writeRoute(s, "artifact-edit", s.handleArtifactEdit))
	rt.Write("POST /v1/artifacts/{id}/pin", writeRoute(s, "artifact-pin", s.handleArtifactPin))
	if rt.allowWrite {
		rt.Feature("artifact-comments")
		rt.Feature("artifact-edit")
		rt.Feature("artifact-bulk-delete")
	}
	rt.Write("POST /v1/artifacts/{id}/comments", writeRoute(s, "artifact-comment", s.handleArtifactComment))
	// Public: a capability id is its own credential and is served here with
	// no cookie; a legacy id checks the device cookie itself (artifactAccess)
	// and redirects to the token URL, because subresources of the sandboxed
	// document carry no cookie.
	rt.Public("GET /a/{id}/{rev}/{path...}", s.handleArtifactEntry)
	rt.Public("GET /a/{id}/{rev}", s.handleArtifactRevRoot)
	rt.Public("GET /a/{id}", s.handleArtifactRoot)
	rt.Public("GET /a/{$}", s.handleArtifactNotFound)
	rt.Public("GET /a", s.handleArtifactNotFound)
	rt.Public("GET /a/t/{token}/{id}/{rev}/{path...}", s.handleArtifactContent)
	rt.Public("GET /a/t/{token}/{id}/{rev}", s.handleArtifactTokenRoot)
}

// artifactActionFor names an artifact write route by path, for auditing
// requests rejected before routing. /v1/artifacts/{id} is "artifact-delete"
// here; artifactMethodAction tells a PATCH (an edit) apart.
func artifactActionFor(path string) (string, bool) {
	p := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(p) < 3 || p[0] != "v1" || p[1] != "artifacts" {
		return "", false
	}
	switch {
	case len(p) == 3 && p[2] == "order":
		return "artifact-order", true
	case len(p) == 3: // DELETE /v1/artifacts/{id} and POST /v1/artifacts/delete
		return "artifact-delete", true
	case len(p) == 4 && p[3] == "pin":
		return "artifact-pin", true
	case len(p) == 4 && p[3] == "comments":
		return "artifact-comment", true
	}
	return "", false
}

// artifactMethodAction corrects a path-derived action for the method: a
// PATCH of /v1/artifacts/{id} is an edit, not a delete.
func artifactMethodAction(method, path, action string) string {
	if method == http.MethodPatch && action == "artifact-delete" && !isArtifactCollectionVerb(path) {
		return "artifact-edit"
	}
	return action
}

// isArtifactCollectionVerb reports a /v1/artifacts/<verb> path whose last
// segment names an action on many artifacts ("order", "delete"), not an id.
func isArtifactCollectionVerb(path string) bool {
	p := strings.Split(strings.TrimPrefix(path, "/"), "/")
	return len(p) == 3 && (p[2] == "order" || p[2] == "delete")
}

// parseSinceParam accepts an RFC 3339 time or a duration back from now
// ("24h", "7d"). Empty is the zero time (no filter).
func parseSinceParam(v string, now time.Time) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	d, err := sessions.ParseSince(v)
	if err != nil {
		return time.Time{}, errors.New("since must be an RFC 3339 time or a duration like 24h or 7d")
	}
	if d <= 0 {
		return time.Time{}, nil
	}
	return now.Add(-d), nil
}

// handleArtifacts is GET /v1/artifacts?project=&since=: newest first.
func (s *Server) handleArtifacts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	since, err := parseSinceParam(q.Get("since"), s.now())
	if err != nil {
		writeError(w, http.StatusBadRequest, codeBadRequest, err.Error())
		return
	}
	list, err := s.artifacts.List(artifacts.Filter{Project: q.Get("project"), Since: since})
	if err != nil {
		logging.Warn("serve: listing artifacts: %s", redactArtifactIDs(err.Error()))
		writeError(w, http.StatusInternalServerError, codeInternal, "listing artifacts failed")
		return
	}
	d, _ := DeviceFrom(r.Context())
	out := make([]artifactView, 0, len(list))
	for _, m := range list {
		v := s.viewOfArtifact(m, d.ID)
		v.Comments = nil // up to 200 x 4000 characters each; GET one for them
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, struct {
		Artifacts []artifactView `json:"artifacts"`
	}{out})
}

// handleArtifact is GET /v1/artifacts/{id}.
func (s *Server) handleArtifact(w http.ResponseWriter, r *http.Request) {
	m, err := s.artifacts.Get(r.PathValue("id"))
	if err != nil {
		status, code, msg := artifactErr(err)
		writeError(w, status, code, msg)
		return
	}
	d, _ := DeviceFrom(r.Context())
	writeJSON(w, http.StatusOK, s.viewOfArtifact(m, d.ID))
}

// artifactErr maps a store error to a status, code and client message.
func artifactErr(err error) (int, string, string) {
	switch {
	case errors.Is(err, artifacts.ErrNotFound):
		return http.StatusNotFound, codeNotFound, "no such artifact"
	case errors.Is(err, artifacts.ErrBadPath):
		return http.StatusBadRequest, codeBadRequest, "invalid artifact path"
	case errors.Is(err, artifacts.ErrInvalid):
		// The store's message names the field and the rule, never an id.
		return http.StatusBadRequest, codeBadRequest, strings.TrimPrefix(err.Error(), artifacts.ErrInvalid.Error()+": ")
	}
	logging.Warn("serve: artifact: %s", redactArtifactIDs(err.Error()))
	return http.StatusInternalServerError, codeInternal, "reading the artifact failed"
}

// artifactPinIn is the body of POST /v1/artifacts/{id}/pin.
type artifactPinIn struct {
	Pinned *bool `json:"pinned"`
}

func (s *Server) handleArtifactPin(r *http.Request, in artifactPinIn, a *auditEntry) outcome {
	id := r.PathValue("id")
	a.Artifact = clip(id)
	if in.Pinned == nil {
		return failure(http.StatusBadRequest, codeBadRequest, `body must be {"pinned": true|false}`)
	}
	m, err := s.artifacts.Get(id)
	if err != nil {
		status, code, msg := artifactErr(err)
		return failure(status, code, msg)
	}
	a.Project = clip(m.Project)
	a.Agent = clip(m.Agent)
	s.auditAttempt(*a)
	m, err = s.artifacts.Pin(id, *in.Pinned)
	if err != nil {
		status, code, msg := artifactErr(err)
		return failure(status, code, msg)
	}
	s.artifactWatch.Kick()
	d, _ := DeviceFrom(r.Context())
	return success(s.viewOfArtifact(m, d.ID))
}

func (s *Server) handleArtifactDelete(r *http.Request, _ emptyIn, a *auditEntry) outcome {
	id := r.PathValue("id")
	a.Artifact = clip(id)
	m, err := s.artifacts.Get(id)
	if err != nil {
		status, code, msg := artifactErr(err)
		return failure(status, code, msg)
	}
	a.Project = clip(m.Project)
	a.Agent = clip(m.Agent)
	s.auditAttempt(*a)
	if _, err := s.artifacts.Remove(id); err != nil {
		status, code, msg := artifactErr(err)
		return failure(status, code, msg)
	}
	s.artifactWatch.Kick()
	return success(okBody)
}

// artifactEditIn is the body of PATCH /v1/artifacts/{id}; an absent field
// is left unchanged.
type artifactEditIn struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
}

// handleArtifactEdit renames an artifact or changes its description. It
// answers with the artifact as one /v1/artifacts list item.
func (s *Server) handleArtifactEdit(r *http.Request, in artifactEditIn, a *auditEntry) outcome {
	id := r.PathValue("id")
	a.Artifact = clip(id)
	if in.Title == nil && in.Description == nil {
		return failure(http.StatusBadRequest, codeBadRequest, `body must set "title" or "description"`)
	}
	m, err := s.artifacts.Get(id)
	if err != nil {
		status, code, msg := artifactErr(err)
		return failure(status, code, msg)
	}
	a.Project = clip(m.Project)
	a.Agent = clip(m.Agent)
	s.auditAttempt(*a)
	m, err = s.artifacts.Edit(id, in.Title, in.Description)
	if err != nil {
		status, code, msg := artifactErr(err)
		return failure(status, code, msg)
	}
	s.artifactWatch.Kick()
	d, _ := DeviceFrom(r.Context())
	v := s.viewOfArtifact(m, d.ID)
	v.Comments = nil
	return success(v)
}

// maxArtifactDeleteIDs caps the ids in one bulk delete.
const maxArtifactDeleteIDs = 500

// artifactBulkDeleteIn is the body of POST /v1/artifacts/delete.
type artifactBulkDeleteIn struct {
	IDs []string `json:"ids"`
}

// artifactDeleteFailure is one id a bulk delete could not delete.
type artifactDeleteFailure struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

// artifactBulkDeleteOut is the bulk delete result: every requested id lands
// in exactly one list.
type artifactBulkDeleteOut struct {
	Deleted []string                `json:"deleted"`
	Missing []string                `json:"missing"`
	Failed  []artifactDeleteFailure `json:"failed"`
}

// handleArtifactBulkDelete deletes many artifacts, pinned or not (the client
// confirms). A bad, unknown or failing id is reported, not fatal, so the
// answer is 200 even when some ids were not deleted. Each id gets the audit
// lines a single delete writes (attempt, then its result) with its origin;
// the request's own line follows. The watcher rescans once for the batch.
func (s *Server) handleArtifactBulkDelete(_ *http.Request, in artifactBulkDeleteIn, a *auditEntry) outcome {
	if in.IDs == nil {
		return failure(http.StatusBadRequest, codeBadRequest, `body must be {"ids": [...]}`)
	}
	if len(in.IDs) > maxArtifactDeleteIDs {
		return failure(http.StatusBadRequest, codeBadRequest, fmt.Sprintf("too many ids (at most %d)", maxArtifactDeleteIDs))
	}
	out := artifactBulkDeleteOut{Deleted: []string{}, Missing: []string{}, Failed: []artifactDeleteFailure{}}
	seen := make(map[string]bool, len(in.IDs))
	for _, id := range in.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		if !artifacts.ValidID(id) {
			out.Failed = append(out.Failed, artifactDeleteFailure{ID: clip(id), Error: "invalid artifact id"})
			continue
		}
		e := *a
		e.Artifact = id
		m, err := s.artifacts.Get(id)
		if err == nil {
			e.Project, e.Agent = clip(m.Project), clip(m.Agent)
			s.auditAttempt(e)
			_, err = s.artifacts.Remove(id)
		}
		switch {
		case err == nil:
			e.Result = "ok"
			out.Deleted = append(out.Deleted, id)
		case errors.Is(err, artifacts.ErrNotFound):
			e.Result = codeNotFound
			out.Missing = append(out.Missing, id)
		default:
			logging.Warn("serve: deleting artifact %s: %s", artifacts.ShortID(id), redactArtifactIDs(err.Error()))
			e.Result = codeInternal
			out.Failed = append(out.Failed, artifactDeleteFailure{ID: id, Error: "deleting the artifact failed"})
		}
		s.recordAudit(e)
	}
	if len(out.Deleted) > 0 {
		s.artifactWatch.Kick()
	}
	return success(out)
}

const (
	// maxArtifactOrderIDs caps the ids in one order request.
	maxArtifactOrderIDs = 500
	// maxArtifactProjectBytes caps the project key (a directory or name).
	maxArtifactProjectBytes = 4096
)

// artifactOrderIn is the body of POST /v1/artifacts/order: one project's
// artifact ids in their new order. project is the group key the list uses
// (the project dir, else its name; "" for artifacts with no project).
type artifactOrderIn struct {
	Project string   `json:"project"`
	IDs     []string `json:"ids"`
}

func (s *Server) handleArtifactOrder(_ *http.Request, in artifactOrderIn, a *auditEntry) outcome {
	if len(in.IDs) > maxArtifactOrderIDs {
		return failure(http.StatusBadRequest, codeBadRequest, "too many ids")
	}
	if len(in.Project) > maxArtifactProjectBytes || !utf8.ValidString(in.Project) || hasControl(in.Project) {
		return failure(http.StatusBadRequest, codeBadRequest, "invalid project")
	}
	for _, id := range in.IDs {
		if !artifacts.ValidID(id) {
			return failure(http.StatusBadRequest, codeBadRequest, "invalid artifact id")
		}
	}
	a.Project = clip(in.Project)
	s.auditAttempt(*a)
	stored, err := s.artifacts.SetOrder(in.Project, in.IDs)
	if err != nil {
		logging.Warn("serve: saving artifact order: %s", redactArtifactIDs(err.Error()))
		return failure(http.StatusInternalServerError, codeInternal, "saving the order")
	}
	s.artifactWatch.Kick()
	return success(struct {
		IDs []string `json:"ids"`
	}{stored})
}
