package serve

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/artifacts"
)

func bulkDeleteBody(t *testing.T, ids ...string) string {
	t.Helper()
	b, err := json.Marshal(map[string][]string{"ids": ids})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestArtifactManageFeatures(t *testing.T) {
	for _, write := range []bool{true, false} {
		ae := newArtifactEnv(t, write)
		got := ae.Server.router.Features()
		for _, f := range []string{"artifact-edit", "artifact-bulk-delete"} {
			if slices.Contains(got, f) != write {
				t.Errorf("allow_write %v: feature %s advertised = %v", write, f, !write)
			}
		}
	}
}

func TestArtifactListSizes(t *testing.T) {
	ae := newArtifactEnv(t, true)
	m := ae.add(t, map[string]string{"a.txt": "12345"}, artifacts.AddOptions{Description: "about"})
	if _, err := ae.store.Update(m.ID, artifacts.UpdateOptions{Source: artifacts.Source{Path: writeTemp(t, "a.txt", "123")}}); err != nil {
		t.Fatal(err)
	}
	w := ae.get("/v1/artifacts")
	var body struct {
		Artifacts []map[string]any `json:"artifacts"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Artifacts) != 1 {
		t.Fatalf("list = %d %s", w.Code, w.Body)
	}
	a := body.Artifacts[0]
	if a["size"] != float64(8) || a["latest_size"] != float64(3) || a["description"] != "about" {
		t.Errorf("size %v latest_size %v description %v", a["size"], a["latest_size"], a["description"])
	}
}

func TestArtifactEditRoute(t *testing.T) {
	ae := newArtifactEnv(t, true)
	m := ae.add(t, map[string]string{"a.md": "# Old"}, artifacts.AddOptions{Description: "d0", Origin: artifacts.Origin{Project: "proj", Agent: "go-engineer"}})
	ae.now = ae.now.Add(time.Hour)

	w := ae.send("PATCH", "/v1/artifacts/"+m.ID, `{"title":"  New title "}`)
	var v map[string]any
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("edit = %d %s", w.Code, w.Body)
	}
	if v["id"] != m.ID || v["title"] != "New title" || v["description"] != "d0" || v["url"] == nil || v["size"] == nil {
		t.Errorf("edit response = %v", v)
	}
	if _, ok := v["comments"]; ok {
		t.Error("edit response carries comments; the list item omits them")
	}
	got, _ := ae.store.Get(m.ID)
	if got.Title != "New title" || got.Description != "d0" || !got.Updated.Equal(m.Updated) {
		t.Errorf("stored = %+v", got)
	}
	if w := ae.send("PATCH", "/v1/artifacts/"+m.ID, `{"description":""}`); w.Code != http.StatusOK {
		t.Errorf("clear description = %d %s", w.Code, w.Body)
	}
	if got, _ := ae.store.Get(m.ID); got.Description != "" || got.Title != "New title" {
		t.Errorf("after clear = %+v", got)
	}

	tests := []struct {
		name, id, body string
		status         int
		msg            string
	}{
		{"unknown id", "aaaaaaaaaa", `{"title":"x"}`, http.StatusNotFound, "no such artifact"},
		{"empty title", m.ID, `{"title":"  "}`, http.StatusBadRequest, "title is empty"},
		{"long title", m.ID, `{"title":"` + strings.Repeat("x", artifacts.MaxTitleRunes+1) + `"}`, http.StatusBadRequest, "title exceeds"},
		{"control char", m.ID, `{"description":"a\u0007b"}`, http.StatusBadRequest, "control character"},
		{"no fields", m.ID, `{}`, http.StatusBadRequest, "title"},
		{"unknown field", m.ID, `{"title":"x","pinned":true}`, http.StatusBadRequest, "unknown field"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := ae.send("PATCH", "/v1/artifacts/"+tt.id, tt.body)
			if w.Code != tt.status || !strings.Contains(decodeError(t, w.Body.String()).Error, tt.msg) {
				t.Errorf("= %d %s, want %d with %q", w.Code, w.Body, tt.status, tt.msg)
			}
		})
	}

	var actions []string
	for _, l := range ae.auditLines(t) {
		if l.Artifact != m.ID {
			continue
		}
		actions = append(actions, l.Action+":"+l.Result)
		if l.Result == auditAttemptResult && (l.Project != "proj" || l.Agent != "go-engineer") {
			t.Errorf("attempt line lacks origin: %+v", l)
		}
	}
	want := "artifact-edit:attempt artifact-edit:ok artifact-edit:attempt artifact-edit:ok " +
		"artifact-edit:attempt artifact-edit:bad_request artifact-edit:attempt artifact-edit:bad_request " +
		"artifact-edit:attempt artifact-edit:bad_request artifact-edit:bad_request artifact-edit:bad_request"
	if got := strings.Join(actions, " "); got != want {
		t.Errorf("audit =\n%s\nwant\n%s", got, want)
	}
}

func TestArtifactBulkDeleteRoute(t *testing.T) {
	ae := newArtifactEnv(t, true)
	o := artifacts.AddOptions{Origin: artifacts.Origin{Project: "proj", Agent: "go-engineer"}}
	a := ae.add(t, map[string]string{"a.txt": "a"}, o)
	o.Pin = true
	b := ae.add(t, map[string]string{"b.txt": "b"}, o)
	keep := ae.add(t, map[string]string{"c.txt": "c"}, artifacts.AddOptions{})
	unknown := strings.Repeat("a", artifacts.IDLen)

	w := ae.send("POST", "/v1/artifacts/delete", bulkDeleteBody(t, a.ID, b.ID, a.ID, unknown, "../x"))
	var out artifactBulkDeleteOut
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("bulk delete = %d %s", w.Code, w.Body)
	}
	if !slices.Equal(out.Deleted, []string{a.ID, b.ID}) || !slices.Equal(out.Missing, []string{unknown}) ||
		len(out.Failed) != 1 || out.Failed[0].ID != "../x" || out.Failed[0].Error != "invalid artifact id" {
		t.Errorf("result = %+v", out)
	}
	for _, id := range []string{a.ID, b.ID} {
		if _, err := ae.store.Get(id); err == nil {
			t.Errorf("%s still there (pinned ones are deleted too)", artifacts.ShortID(id))
		}
	}
	if _, err := ae.store.Get(keep.ID); err != nil {
		t.Errorf("unrequested artifact gone: %v", err)
	}

	// Empty arrays, not null, so the client can iterate.
	w = ae.send("POST", "/v1/artifacts/delete", `{"ids":[]}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"deleted":[]`) || !strings.Contains(w.Body.String(), `"failed":[]`) {
		t.Errorf("empty = %d %s", w.Code, w.Body)
	}

	var lines []string
	for _, l := range ae.auditLines(t) {
		lines = append(lines, l.Action+":"+l.Result+":"+l.Artifact)
		if l.Artifact == a.ID && (l.Project != "proj" || l.Agent != "go-engineer") {
			t.Errorf("per-id line lacks origin: %+v", l)
		}
	}
	want := []string{
		"artifact-delete:attempt:" + a.ID, "artifact-delete:ok:" + a.ID,
		"artifact-delete:attempt:" + b.ID, "artifact-delete:ok:" + b.ID,
		"artifact-delete:not_found:" + unknown,
		"artifact-delete:ok:", // the request itself
		"artifact-delete:ok:", // the empty request
	}
	if !slices.Equal(lines, want) {
		t.Errorf("audit =\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestArtifactBulkDeleteRejects(t *testing.T) {
	ae := newArtifactEnv(t, true)
	m := ae.add(t, map[string]string{"a.txt": "a"}, artifacts.AddOptions{})
	many := make([]string, maxArtifactDeleteIDs+1)
	for i := range many {
		many[i] = m.ID
	}
	tests := []struct{ name, body string }{
		{"too many ids", bulkDeleteBody(t, many...)},
		{"no ids", `{}`},
		{"unknown field", `{"ids":[],"force":true}`},
		{"not a list", `{"ids":"x"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if w := ae.send("POST", "/v1/artifacts/delete", tt.body); w.Code != http.StatusBadRequest {
				t.Errorf("= %d %s", w.Code, w.Body)
			}
		})
	}
	if _, err := ae.store.Get(m.ID); err != nil {
		t.Errorf("a refused request deleted: %v", err)
	}
}

// "delete" is a route of its own: neither DELETE nor PATCH of
// /v1/artifacts/{id} nor GET of one artifact treats it as an id that exists.
func TestArtifactBulkDeleteNotCapturedByID(t *testing.T) {
	ae := newArtifactEnv(t, true)
	m := ae.add(t, map[string]string{"a.txt": "a"}, artifacts.AddOptions{})
	w := ae.send("POST", "/v1/artifacts/delete", bulkDeleteBody(t, m.ID))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"deleted":["`+m.ID+`"]`) {
		t.Fatalf("POST delete = %d %s", w.Code, w.Body)
	}
	if w := ae.send("PATCH", "/v1/artifacts/delete", `{"title":"x"}`); w.Code != http.StatusNotFound {
		t.Errorf("PATCH /v1/artifacts/delete = %d", w.Code)
	}
	if w := ae.get("/v1/artifacts/delete"); w.Code != http.StatusNotFound {
		t.Errorf("GET /v1/artifacts/delete = %d", w.Code)
	}
}

func TestArtifactManageRoutesNeedDeviceWriteAndCSRF(t *testing.T) {
	routes := []struct{ name, method, body string }{
		{"artifact-edit", "PATCH", `{"title":"x"}`},
		{"artifact-delete", "POST", ""},
	}
	pathFor := func(name string, m artifacts.Meta) string {
		if name == "artifact-edit" {
			return "/v1/artifacts/" + m.ID
		}
		return "/v1/artifacts/delete"
	}
	bodyFor := func(body string, m artifacts.Meta) string {
		if body == "" {
			return bulkDeleteBody(t, m.ID)
		}
		return body
	}
	for _, rt := range routes {
		t.Run(rt.name, func(t *testing.T) {
			// No device cookie: 401, nothing changes.
			ae := newArtifactEnv(t, true)
			m := ae.add(t, map[string]string{"a.txt": "a"}, artifacts.AddOptions{})
			r := httptest.NewRequest(rt.method, pathFor(rt.name, m), strings.NewReader(bodyFor(rt.body, m)))
			r.RemoteAddr = "192.168.1.20:51515"
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set(CSRFHeader, "1")
			w := httptest.NewRecorder()
			ae.Handler().ServeHTTP(w, r)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("no device = %d", w.Code)
			}

			// No CSRF header: refused and audited under the route's action.
			w = ae.send(rt.method, pathFor(rt.name, m), bodyFor(rt.body, m), withoutHeader(CSRFHeader))
			if w.Code != http.StatusForbidden || decodeError(t, w.Body.String()).Code != codeCSRF {
				t.Errorf("no CSRF = %d %s", w.Code, w.Body)
			}
			if got, err := ae.store.Get(m.ID); err != nil || got.Title != m.Title {
				t.Errorf("write took effect: %+v %v", got, err)
			}
			lines := ae.auditLines(t)
			if len(lines) != 1 || lines[0].Action != rt.name || lines[0].Result != codeCSRF {
				t.Errorf("CSRF audit = %+v", lines)
			}
			if rt.name == "artifact-delete" && lines[0].Artifact != "" {
				t.Errorf("bulk path segment audited as an artifact id: %+v", lines[0])
			}

			// allow_write off: refused and audited.
			ro := newArtifactEnv(t, false)
			m = ro.add(t, map[string]string{"a.txt": "a"}, artifacts.AddOptions{})
			w = ro.send(rt.method, pathFor(rt.name, m), bodyFor(rt.body, m))
			if w.Code != http.StatusForbidden || decodeError(t, w.Body.String()).Code != codeWriteDisabled {
				t.Errorf("allow_write off = %d %s", w.Code, w.Body)
			}
			if got, err := ro.store.Get(m.ID); err != nil || got.Title != m.Title {
				t.Errorf("write took effect: %+v %v", got, err)
			}
			lines = ro.auditLines(t)
			if len(lines) != 1 || lines[0].Action != rt.name || lines[0].Result != codeWriteDisabled {
				t.Errorf("allow_write audit = %+v", lines)
			}
		})
	}
}
