package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/artifactkit"
	"github.com/blsmth/agentctl/internal/artifacts"
)

const goodSpec = `{"kind":"comparison","title":"Which queue?","blocks":[{"type":"text","text":"x </script><!-- y"}]}`

func TestArtifactRenderPublishes(t *testing.T) {
	h := newArtifactHarness(t)
	spec := writeTmp(t, "spec.json", goodSpec)
	var out bytes.Buffer
	if err := h.env.render(&out, ArtifactRenderOptions{Path: spec, Description: "d", Pin: true, NoNotify: true, JSON: true}); err != nil {
		t.Fatal(err)
	}
	var v artifactView
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		t.Fatalf("bad json %q: %v", out.String(), err)
	}
	if v.Title != "Which queue?" || v.Kind != "html" || !v.Pinned || v.Description != "d" || v.Agent != "go-engineer" {
		t.Errorf("view = %+v", v)
	}
	dir, err := h.env.store().RevDir(v.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, v.Entry))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `id="spec"`) || strings.Contains(string(data), "x </script><!--") {
		t.Error("stored page lacks the spec element or has an unescaped spec string")
	}
}

func TestArtifactRenderTitleOverride(t *testing.T) {
	h := newArtifactHarness(t)
	var out bytes.Buffer
	if err := h.env.render(&out, ArtifactRenderOptions{Path: writeTmp(t, "s.json", goodSpec), Title: "Custom", JSON: true}); err != nil {
		t.Fatal(err)
	}
	var v artifactView
	_ = json.Unmarshal(out.Bytes(), &v)
	if v.Title != "Custom" {
		t.Errorf("title = %q", v.Title)
	}
}

func TestArtifactRenderStdin(t *testing.T) {
	h := newArtifactHarness(t)
	e := h.env
	e.stdin = strings.NewReader(goodSpec)
	var out bytes.Buffer
	if err := e.render(&out, ArtifactRenderOptions{Path: "-", JSON: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Which queue?") {
		t.Errorf("out = %s", out.String())
	}
}

func TestArtifactRenderInvalidSpecIsNotPublished(t *testing.T) {
	h := newArtifactHarness(t)
	spec := writeTmp(t, "bad.json", `{"kind":"report","title":"T","blocks":[{"type":"chart","chart":"bar","labels":["a","b"],"series":[{"name":"s","values":[1]}]}]}`)
	var out bytes.Buffer
	err := h.env.render(&out, ArtifactRenderOptions{Path: spec})
	var errs artifactkit.Errors
	if err == nil || !errors.As(err, &errs) {
		t.Fatalf("err = %v, want validation errors", err)
	}
	if !strings.Contains(err.Error(), "blocks[0].series[0].values") || !strings.Contains(err.Error(), "sources") {
		t.Errorf("error lacks paths: %v", err)
	}
	list, lerr := h.env.store().List(artifacts.Filter{})
	if lerr != nil || len(list) != 0 {
		t.Errorf("published despite errors: %v %v", list, lerr)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestArtifactRenderOutWritesWithoutPublishing(t *testing.T) {
	h := newArtifactHarness(t)
	dest := filepath.Join(t.TempDir(), "sub", "page.html")
	var out bytes.Buffer
	if err := h.env.render(&out, ArtifactRenderOptions{Path: writeTmp(t, "s.json", goodSpec), Out: dest}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dest)
	if err != nil || !strings.Contains(string(data), "<!doctype html>") {
		t.Fatalf("output file: %v", err)
	}
	if !strings.Contains(out.String(), "not published") {
		t.Errorf("stdout = %q", out.String())
	}
	list, _ := h.env.store().List(artifacts.Filter{})
	if len(list) != 0 {
		t.Errorf("--out published: %v", list)
	}
	if err := h.env.render(&out, ArtifactRenderOptions{Path: writeTmp(t, "bad.json", `{}`), Out: filepath.Join(t.TempDir(), "x.html")}); err == nil {
		t.Error("--out wrote an invalid spec")
	}
}

func TestArtifactRenderUpdatePublishesRevision(t *testing.T) {
	h := newArtifactHarness(t)
	var out bytes.Buffer
	if err := h.env.render(&out, ArtifactRenderOptions{Path: writeTmp(t, "s.json", goodSpec), JSON: true}); err != nil {
		t.Fatal(err)
	}
	var first artifactView
	_ = json.Unmarshal(out.Bytes(), &first)

	v2 := strings.Replace(goodSpec, "Which queue?", "Which queue now?", 1)
	out.Reset()
	if err := h.env.render(&out, ArtifactRenderOptions{Path: writeTmp(t, "s2.json", v2), Update: first.ID, Note: "retitled", JSON: true}); err != nil {
		t.Fatal(err)
	}
	var second artifactView
	_ = json.Unmarshal(out.Bytes(), &second)
	if second.ID != first.ID || len(second.Revs) != 2 || second.Title != "Which queue now?" || second.Revs[1].Note != "retitled" {
		t.Errorf("after update: %+v", second)
	}
	list, _ := h.env.store().List(artifacts.Filter{})
	if len(list) != 1 {
		t.Errorf("update created a second artifact: %d", len(list))
	}
}

func TestArtifactRenderFlagConflicts(t *testing.T) {
	h := newArtifactHarness(t)
	spec := writeTmp(t, "s.json", goodSpec)
	for name, o := range map[string]ArtifactRenderOptions{
		"out+update":  {Path: spec, Out: "x.html", Update: "abc"},
		"note only":   {Path: spec, Note: "n"},
		"pin+update":  {Path: spec, Update: "abc", Pin: true},
		"no spec":     {},
		"missing":     {Path: filepath.Join(t.TempDir(), "nope.json")},
		"update miss": {Path: spec, Update: "doesnotexist"},
		"key+update":  {Path: spec, Key: "k", Update: "abc"},
		"key+out":     {Path: spec, Key: "k", Out: "x.html"},
		"bad key":     {Path: spec, Key: "Bad Key"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := h.env.render(&bytes.Buffer{}, o); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func writeTestBrand(t *testing.T, name, firm string) {
	t.Helper()
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	dir := filepath.Join(xdg, "agentctl", "brands", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "brand.json"), []byte(`{"name":"`+firm+`","footer":"Confidential"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func renderToFile(t *testing.T, spec string, o ArtifactRenderOptions) (string, error) {
	t.Helper()
	h := newArtifactHarness(t)
	o.Path = writeTmp(t, "spec.json", spec)
	o.Out = filepath.Join(t.TempDir(), "out.html")
	var out bytes.Buffer
	if err := h.env.render(&out, o); err != nil {
		return "", err
	}
	data, err := os.ReadFile(o.Out)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), nil
}

func TestArtifactRenderBrandFlagOverridesSpec(t *testing.T) {
	writeTestBrand(t, "flagged", "Flag Firm")
	spec := `{"kind":"comparison","title":"T","brand":"does-not-exist","blocks":[{"type":"text","text":"x"}]}`
	html, err := renderToFile(t, spec, ArtifactRenderOptions{Brand: "flagged"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, `<span class="brand-firm">Flag Firm</span>`) || !strings.Contains(html, "Confidential</footer>") {
		t.Error("flag brand not applied")
	}
}

func TestArtifactRenderSpecBrand(t *testing.T) {
	writeTestBrand(t, "fromspec", "Spec Firm")
	spec := `{"kind":"comparison","title":"T","brand":"fromspec","client":"Acme","blocks":[{"type":"text","text":"x"}]}`
	html, err := renderToFile(t, spec, ArtifactRenderOptions{})
	if err != nil || !strings.Contains(html, "Spec Firm") {
		t.Errorf("err = %v", err)
	}
}

func TestArtifactRenderUnknownBrandIsAnError(t *testing.T) {
	writeTestBrand(t, "only-one", "One")
	for name, o := range map[string]ArtifactRenderOptions{"flag": {Brand: "nope"}, "spec": {}} {
		spec := goodSpec
		if name == "spec" {
			spec = `{"kind":"comparison","title":"T","brand":"nope","blocks":[{"type":"text","text":"x"}]}`
		}
		_, err := renderToFile(t, spec, o)
		if err == nil || !strings.Contains(err.Error(), `unknown brand "nope"`) || !strings.Contains(err.Error(), "available: only-one") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestArtifactRenderWithoutBrandIsUnbranded(t *testing.T) {
	html, err := renderToFile(t, `{"kind":"comparison","title":"T","client":"Acme","blocks":[{"type":"text","text":"x"}]}`, ArtifactRenderOptions{})
	if err != nil || strings.Contains(html, "brand-bar") {
		t.Errorf("err = %v", err)
	}
}

func TestArtifactBrandListAndCheck(t *testing.T) {
	root := filepath.Join(t.TempDir(), "brands")
	var out bytes.Buffer
	if err := listBrands(&out, root); err != nil || !strings.Contains(out.String(), "No brands. Create one as "+filepath.Join(root, "<name>")) {
		t.Errorf("empty list = %q %v", out.String(), err)
	}
	for name, js := range map[string]string{"good": `{"name":"Good Co"}`, "bad": `{"name":"Bad","colors":{"accent":"#aaaaaa","c1":"red"},"x":1}`} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name, "brand.json"), []byte(js), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out.Reset()
	if err := listBrands(&out, root); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "good\tGood Co") || !strings.Contains(out.String(), "bad\t(invalid") {
		t.Errorf("list = %q", out.String())
	}
	out.Reset()
	if err := checkBrand(&out, root, "good"); err != nil || !strings.Contains(out.String(), "is valid") {
		t.Errorf("check good = %q %v", out.String(), err)
	}
	out.Reset()
	if err := checkBrand(&out, root, "bad"); err == nil {
		t.Error("check bad: want a non-nil error")
	}
	for _, want := range []string{"colors.accent: contrast ratio", "colors.c1:", "x: unknown field"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("check output lacks %q:\n%s", want, out.String())
		}
	}
	if err := checkBrand(&out, root, "missing"); err == nil || !strings.Contains(err.Error(), "available: bad, good") {
		t.Errorf("check missing = %v", err)
	}
}

func TestNewOnlyFlagsErrorNamesPassedFlags(t *testing.T) {
	for name, tc := range map[string]struct {
		o    ArtifactRenderOptions
		want string
	}{
		"pin":  {ArtifactRenderOptions{Pin: true}, "--pin applies to"},
		"desc": {ArtifactRenderOptions{Description: "x"}, "--description applies to"},
		"two":  {ArtifactRenderOptions{Pin: true, NoNotify: true}, "--pin, --no-notify apply to a new artifact; they cannot"},
	} {
		t.Run(name, func(t *testing.T) {
			err := newOnlyFlagsError(tc.o)
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %q, want %q", err, tc.want)
			}
			if name != "two" && strings.Contains(err.Error(), "--no-notify") {
				t.Errorf("names an unpassed flag: %q", err)
			}
		})
	}
}

// onePixelPNG is a valid 1x1 PNG.
var onePixelPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0xf8, 0xcf, 0xc0, 0xf0,
	0x1f, 0x00, 0x05, 0x05, 0x02, 0x00, 0x5f, 0xc8, 0xf1, 0xd2, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45,
	0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
}

const imageSpecJSON = `{"kind":"diagram","title":"Shot","blocks":[{"type":"image","src":"shot.png","alt":"A shot"}]}`

func TestArtifactRenderInlinesImagesRelativeToSpec(t *testing.T) {
	h := newArtifactHarness(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "shot.png"), onePixelPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	spec := filepath.Join(dir, "spec.json")
	if err := os.WriteFile(spec, []byte(imageSpecJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir()) // the spec's directory, not cwd, is the base
	dest := filepath.Join(t.TempDir(), "page.html")
	if err := h.env.render(&bytes.Buffer{}, ArtifactRenderOptions{Path: spec, Out: dest}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(dest)
	if !strings.Contains(string(data), "data:image/png;base64,") {
		t.Error("page lacks the inlined image")
	}
}

func TestArtifactRenderStdinImagesUseCwd(t *testing.T) {
	h := newArtifactHarness(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "shot.png"), onePixelPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	e := h.env
	e.stdin = strings.NewReader(imageSpecJSON)
	dest := filepath.Join(t.TempDir(), "page.html")
	if err := e.render(&bytes.Buffer{}, ArtifactRenderOptions{Path: "-", Out: dest}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(dest)
	if !strings.Contains(string(data), "data:image/png;base64,") {
		t.Error("page lacks the inlined image")
	}
}

func TestArtifactRenderMissingImageNamesBlock(t *testing.T) {
	h := newArtifactHarness(t)
	spec := writeTmp(t, "s.json", imageSpecJSON)
	err := h.env.render(&bytes.Buffer{}, ArtifactRenderOptions{Path: spec, Out: filepath.Join(t.TempDir(), "x.html")})
	if err == nil || !strings.Contains(err.Error(), "blocks[0].src") {
		t.Errorf("err = %v", err)
	}
}

func TestRunArtifactBlocks(t *testing.T) {
	var all, one bytes.Buffer
	if err := RunArtifactBlocks(&all, ""); err != nil || !strings.Contains(all.String(), "\nkpis: items*[") {
		t.Fatalf("all blocks: err=%v out=%q", err, all.String())
	}
	if err := RunArtifactBlocks(&one, "risks"); err != nil || !strings.Contains(one.String(), "likelihood*: low|medium|high") {
		t.Fatalf("one block: err=%v out=%q", err, one.String())
	}
	if err := RunArtifactBlocks(&one, "nope"); err == nil {
		t.Error("unknown type accepted")
	}
}

func TestArtifactRenderKeyUpsert(t *testing.T) {
	h := newArtifactHarness(t)
	run := func(spec string, o ArtifactRenderOptions) artifactView {
		t.Helper()
		var out bytes.Buffer
		o.Path, o.Key, o.JSON = writeTmp(t, "s.json", spec), "wodwo-status", true
		if err := h.env.render(&out, o); err != nil {
			t.Fatal(err)
		}
		var v artifactView
		if err := json.Unmarshal(out.Bytes(), &v); err != nil {
			t.Fatalf("bad json %q: %v", out.String(), err)
		}
		return v
	}
	first := run(goodSpec, ArtifactRenderOptions{Pin: true, NoNotify: true, Description: "d"})
	if first.Key != "wodwo-status" || len(first.Revs) != 1 || !first.Pinned || !first.NoNotify || first.Description != "d" {
		t.Errorf("first run = %+v", first)
	}
	// Scripts pass the creation flags every run; a revision ignores them, and --note applies.
	second := run(strings.Replace(goodSpec, "Which queue?", "Which queue now?", 1), ArtifactRenderOptions{Pin: true, NoNotify: true, Description: "other", Note: "daily"})
	if second.ID != first.ID || len(second.Revs) != 2 || second.Title != "Which queue now?" || second.Revs[1].Note != "daily" || second.Description != "d" {
		t.Errorf("second run = %+v", second)
	}
	if list, _ := h.env.store().List(artifacts.Filter{}); len(list) != 1 {
		t.Errorf("artifacts = %d, want 1", len(list))
	}
}

const warnSpec = `{"kind":"comparison","title":"T","summary":"` + longSummary + `","blocks":[{"type":"text","title":"1. Intro","text":"x"}]}`
const longSummary = "w w w w w w w w w w w w w w w w w w w w w w w w w w w w w w w"

func TestArtifactRenderWarnsButStillPublishes(t *testing.T) {
	h := newArtifactHarness(t)
	spec := writeTmp(t, "spec.json", warnSpec)
	var out bytes.Buffer
	if err := h.env.render(&out, ArtifactRenderOptions{Path: spec, JSON: true}); err != nil {
		t.Fatal(err)
	}
	errs := h.errBuf.String()
	for _, want := range []string{"warning: summary: summary is 31 words", "warning: blocks[0].title: do not number titles"} {
		if !strings.Contains(errs, want) {
			t.Errorf("stderr %q lacks %q", errs, want)
		}
	}
	var v struct {
		ID       string
		Warnings []artifactkit.Warning
	}
	if err := json.Unmarshal(out.Bytes(), &struct {
		ID       *string `json:"id"`
		Warnings *[]artifactkit.Warning
	}{&v.ID, &v.Warnings}); err != nil {
		t.Fatal(err)
	}
	if v.ID == "" || len(v.Warnings) != 2 || v.Warnings[0].Path != "summary" {
		t.Errorf("json = %s", out.String())
	}
	if _, err := h.env.store().Get(v.ID); err != nil {
		t.Errorf("artifact not published: %v", err)
	}
}

func TestArtifactRenderWarningsWithOutAndPlainOutput(t *testing.T) {
	h := newArtifactHarness(t)
	o := ArtifactRenderOptions{Path: writeTmp(t, "spec.json", warnSpec), Out: filepath.Join(t.TempDir(), "o.html")}
	var out bytes.Buffer
	if err := h.env.render(&out, o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.errBuf.String(), "warning: summary:") || strings.Contains(out.String(), "warning") {
		t.Errorf("stderr=%q stdout=%q", h.errBuf.String(), out.String())
	}
	if _, err := os.Stat(o.Out); err != nil {
		t.Error(err)
	}
	o.JSON = true
	out.Reset()
	if err := h.env.render(&out, o); err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(out.Bytes(), &obj); err != nil || len(obj["warnings"].([]any)) != 2 || obj["published"] != false {
		t.Errorf("json = %s (%v)", out.String(), err)
	}
}

func TestArtifactRenderCleanJSONHasEmptyWarnings(t *testing.T) {
	h := newArtifactHarness(t)
	var out bytes.Buffer
	if err := h.env.render(&out, ArtifactRenderOptions{Path: writeTmp(t, "spec.json", goodSpec), JSON: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"warnings": []`) || strings.Contains(h.errBuf.String(), "warning:") {
		t.Errorf("stdout=%s stderr=%q", out.String(), h.errBuf.String())
	}
}

// pageMeta returns the _meta object embedded in the stored page of revision
// rev (0 = latest), or nil when the spec has none.
func pageMeta(t *testing.T, h *artifactHarness, id string, rev int) map[string]any {
	t.Helper()
	dir, err := h.env.store().RevDir(id, rev)
	if err != nil {
		t.Fatal(err)
	}
	return metaOfPage(t, filepath.Join(dir, "index.html"))
}

func metaOfPage(t *testing.T, file string) map[string]any {
	t.Helper()
	page, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)id="spec">(.*?)</script>`).FindSubmatch(page)
	if m == nil {
		t.Fatal("no spec element in page")
	}
	var spec map[string]any
	if err := json.Unmarshal(m[1], &spec); err != nil {
		t.Fatalf("spec: %v", err)
	}
	meta, _ := spec["_meta"].(map[string]any)
	return meta
}

func TestArtifactRenderStampsMeta(t *testing.T) {
	h := newArtifactHarness(t)
	render := func(o ArtifactRenderOptions) artifactView {
		t.Helper()
		var out bytes.Buffer
		o.Path, o.JSON = writeTmp(t, "s.json", goodSpec), true
		if err := h.env.render(&out, o); err != nil {
			t.Fatal(err)
		}
		var v artifactView
		if err := json.Unmarshal(out.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	checkRev := func(id string, rev int, wantRev float64, wantNote string) {
		t.Helper()
		m := pageMeta(t, h, id, rev)
		if m["rev"] != wantRev {
			t.Fatalf("rev %d: _meta = %v, want rev %v", rev, m, wantRev)
		}
		if note, _ := m["note"].(string); note != wantNote {
			t.Errorf("rev %d: note = %q, want %q", rev, note, wantNote)
		}
		ts, _ := m["published"].(string)
		if p, err := time.Parse(time.RFC3339, ts); err != nil || !strings.HasSuffix(ts, "Z") || time.Since(p) > time.Minute {
			t.Errorf("rev %d: published = %q (%v)", rev, ts, err)
		}
	}

	// A fresh add is rev 1, and a note has nothing to describe.
	a := render(ArtifactRenderOptions{Note: ""})
	checkRev(a.ID, 0, 1, "")
	// --update on a 3-revision artifact stamps 4 with the note.
	render(ArtifactRenderOptions{Update: a.ID, Note: "second"})
	render(ArtifactRenderOptions{Update: a.ID, Note: "third"})
	v := render(ArtifactRenderOptions{Update: a.ID, Note: "measured the baseline"})
	if len(v.Revs) != 4 {
		t.Fatalf("revs = %d", len(v.Revs))
	}
	checkRev(a.ID, 0, 4, "measured the baseline")
	checkRev(a.ID, 2, 2, "second")

	// --key: create is rev 1, a revision is latest+1.
	k := render(ArtifactRenderOptions{Key: "daily"})
	checkRev(k.ID, 0, 1, "")
	render(ArtifactRenderOptions{Key: "daily", Note: "again"})
	checkRev(k.ID, 0, 2, "again")
}

func TestArtifactRenderIgnoresAuthoredMeta(t *testing.T) {
	h := newArtifactHarness(t)
	const warn = "warning: _meta: ignored; render stamps it"
	for name, meta := range map[string]string{
		"forged":      `{"rev":99,"note":"forged","published":"2001-01-01T00:00:00Z"}`,
		"unknown key": `{"bogus":1}`,
	} {
		t.Run(name, func(t *testing.T) {
			h.errBuf.Reset()
			spec := strings.Replace(goodSpec, `{"kind"`, `{"_meta":`+meta+`,"kind"`, 1)
			var out bytes.Buffer
			if err := h.env.render(&out, ArtifactRenderOptions{Path: writeTmp(t, "s.json", spec), Key: "k-" + strings.ReplaceAll(name, " ", "-"), Note: "real", JSON: true}); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(h.errBuf.String(), warn) {
				t.Errorf("stderr = %q", h.errBuf.String())
			}
			var v artifactView
			_ = json.Unmarshal(out.Bytes(), &v)
			m := pageMeta(t, h, v.ID, 0)
			if m["rev"] != float64(1) || m["bogus"] != nil || m["note"] != nil || strings.HasPrefix(m["published"].(string), "2001") {
				t.Errorf("_meta = %v", m)
			}
		})
	}
}

func TestArtifactRenderRepublishesEmbeddedSpec(t *testing.T) {
	h := newArtifactHarness(t)
	var out bytes.Buffer
	if err := h.env.render(&out, ArtifactRenderOptions{Path: writeTmp(t, "s.json", goodSpec), Key: "rt", JSON: true}); err != nil {
		t.Fatal(err)
	}
	var v artifactView
	_ = json.Unmarshal(out.Bytes(), &v)
	dir, _ := h.env.store().RevDir(v.ID, 0)
	page, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)id="spec">(.*?)</script>`).FindSubmatch(page)
	if m == nil {
		t.Fatal("no spec element")
	}
	for want := 2; want <= 3; want++ {
		if err := h.env.render(&bytes.Buffer{}, ArtifactRenderOptions{Path: writeTmp(t, "embedded.json", string(m[1])), Key: "rt", JSON: true}); err != nil {
			t.Fatalf("republish: %v", err)
		}
		if got := pageMeta(t, h, v.ID, 0)["rev"]; got != float64(want) {
			t.Errorf("rev = %v, want %d", got, want)
		}
	}
}

func TestArtifactRenderOutHasNoMeta(t *testing.T) {
	h := newArtifactHarness(t)
	dest := filepath.Join(t.TempDir(), "p.html")
	spec := strings.Replace(goodSpec, `{"kind"`, `{"_meta":{"rev":99},"kind"`, 1)
	if err := h.env.render(&bytes.Buffer{}, ArtifactRenderOptions{Path: writeTmp(t, "s.json", spec), Out: dest}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.errBuf.String(), "_meta: ignored") {
		t.Errorf("no warning: %q", h.errBuf.String())
	}
	if m := metaOfPage(t, dest); m != nil {
		t.Errorf("--out page has _meta %v", m)
	}
}

func compareSpec(open, rows string) string {
	return `{"kind":"comparison","title":"Daily","compare":"previous","blocks":[` +
		`{"type":"kpis","title":"Health","items":[{"label":"Open","value":` + open + `,"better":"lower"}]},` +
		`{"type":"table","title":"PRs","row_key":"id","columns":[{"key":"id","label":"PR"}],"rows":[` + rows + `]}]}`
}

func renderView(t *testing.T, h *artifactHarness, spec string, o ArtifactRenderOptions) artifactView {
	t.Helper()
	var out bytes.Buffer
	o.Path, o.JSON = writeTmp(t, "s.json", spec), true
	if err := h.env.render(&out, o); err != nil {
		t.Fatal(err)
	}
	var v artifactView
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestArtifactRenderComparePrevious(t *testing.T) {
	h := newArtifactHarness(t)
	first := renderView(t, h, compareSpec("10", `{"id":"a"},{"id":"b"}`), ArtifactRenderOptions{Key: "daily"})
	if m := pageMeta(t, h, first.ID, 0); m["compare"] != nil {
		t.Errorf("first publish has _meta.compare: %v", m)
	}
	if !strings.Contains(h.errBuf.String(), "compare: skipped") {
		t.Errorf("no skip note for the first publish: %q", h.errBuf.String())
	}

	renderView(t, h, compareSpec("7", `{"id":"b"},{"id":"c"}`), ArtifactRenderOptions{Key: "daily"})
	m := pageMeta(t, h, first.ID, 0)
	cmp, _ := m["compare"].(map[string]any)
	if m["rev"] != float64(2) || cmp["rev"] != float64(1) || cmp["date"] == "" {
		t.Errorf("_meta = %v", m)
	}
	tbl, _ := m["tables"].(map[string]any)["1"].(map[string]any)
	if !reflect.DeepEqual(tbl["new"], []any{"c"}) || tbl["gone"] != float64(1) {
		t.Errorf("tables = %v", m["tables"])
	}
	if !reflect.DeepEqual(m["sparks"], []any{"0.0"}) {
		t.Errorf("sparks = %v", m["sparks"])
	}
	dir, _ := h.env.store().RevDir(first.ID, 0)
	page, _ := os.ReadFile(filepath.Join(dir, "index.html"))
	for _, want := range []string{`"delta":-3`, `"trend":"good"`, `"spark":[10,7]`} {
		if !strings.Contains(string(page), want) {
			t.Errorf("page lacks %s", want)
		}
	}

	// A third render extends the spark that render wrote.
	renderView(t, h, compareSpec("8", `{"id":"b"}`), ArtifactRenderOptions{Key: "daily"})
	dir, _ = h.env.store().RevDir(first.ID, 0)
	page, _ = os.ReadFile(filepath.Join(dir, "index.html"))
	if !strings.Contains(string(page), `"spark":[10,7,8]`) {
		t.Errorf("spark did not grow: %s", page)
	}
}

func TestArtifactRenderCompareUpdate(t *testing.T) {
	h := newArtifactHarness(t)
	a := renderView(t, h, compareSpec("10", `{"id":"a"}`), ArtifactRenderOptions{})
	renderView(t, h, compareSpec("12", `{"id":"a"}`), ArtifactRenderOptions{Update: a.ID})
	m := pageMeta(t, h, a.ID, 0)
	if cmp, _ := m["compare"].(map[string]any); cmp["rev"] != float64(1) {
		t.Errorf("--update _meta = %v", m)
	}
}

func TestArtifactRenderCompareOutIsSkipped(t *testing.T) {
	h := newArtifactHarness(t)
	renderView(t, h, compareSpec("10", `{"id":"a"}`), ArtifactRenderOptions{Key: "daily"})
	dest := filepath.Join(t.TempDir(), "p.html")
	if err := h.env.render(&bytes.Buffer{}, ArtifactRenderOptions{Path: writeTmp(t, "s.json", compareSpec("9", `{"id":"a"}`)), Out: dest}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.errBuf.String(), "compare: skipped, --out") {
		t.Errorf("no --out note: %q", h.errBuf.String())
	}
	page, _ := os.ReadFile(dest)
	if strings.Contains(string(page), `"delta"`) || metaOfPage(t, dest) != nil {
		t.Error("--out page was compared")
	}
}

func TestArtifactRenderComparePreviousNotAKitPage(t *testing.T) {
	h := newArtifactHarness(t)
	h.env.stdin = strings.NewReader("<html>plain page</html>")
	var out bytes.Buffer
	if err := h.env.add(&out, ArtifactAddOptions{Path: "-", Title: "plain", Kind: artifacts.KindHTML, Entry: "index.html", JSON: true}); err != nil {
		t.Fatal(err)
	}
	var plain artifactView
	_ = json.Unmarshal(out.Bytes(), &plain)

	renderView(t, h, compareSpec("10", `{"id":"a"}`), ArtifactRenderOptions{Update: plain.ID})
	if !strings.Contains(h.errBuf.String(), "compare: skipped, revision 1: not a kit page") {
		t.Errorf("stderr = %q", h.errBuf.String())
	}
	m := pageMeta(t, h, plain.ID, 0)
	if m["rev"] != float64(2) || m["compare"] != nil {
		t.Errorf("_meta = %v", m)
	}
}

func TestArtifactRenderComparePreviousSpecUnparseable(t *testing.T) {
	h := newArtifactHarness(t)
	h.env.stdin = strings.NewReader(`<script type="application/json" id="spec">{nope</script>`)
	var out bytes.Buffer
	if err := h.env.add(&out, ArtifactAddOptions{Path: "-", Title: "broken", Kind: artifacts.KindHTML, Entry: "index.html", JSON: true}); err != nil {
		t.Fatal(err)
	}
	var broken artifactView
	_ = json.Unmarshal(out.Bytes(), &broken)
	renderView(t, h, compareSpec("10", `{"id":"a"}`), ArtifactRenderOptions{Update: broken.ID})
	if !strings.Contains(h.errBuf.String(), "compare: skipped") {
		t.Errorf("stderr = %q", h.errBuf.String())
	}
}

func TestArtifactRenderWithoutCompareKeyIsUntouched(t *testing.T) {
	h := newArtifactHarness(t)
	spec := strings.Replace(compareSpec("10", `{"id":"a"}`), `"compare":"previous",`, "", 1)
	a := renderView(t, h, spec, ArtifactRenderOptions{Key: "k"})
	renderView(t, h, spec, ArtifactRenderOptions{Key: "k"})
	if m := pageMeta(t, h, a.ID, 0); m["compare"] != nil || m["tables"] != nil {
		t.Errorf("_meta = %v", m)
	}
}
