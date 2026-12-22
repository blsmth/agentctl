package cmd

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/artifacts"
)

func lockSpec(style string) string {
	theme := ""
	if style != "" {
		theme = `"theme":{"style":"` + style + `"},`
	}
	return `{"shape":"briefing",` + theme + `"title":"Daily","blocks":[{"type":"text","text":"x"},{"type":"sources","items":[{"label":"a","url":"https://example.com"}]}]}`
}

func renderErr(t *testing.T, h *artifactHarness, spec string, o ArtifactRenderOptions) error {
	t.Helper()
	o.Path = writeTmp(t, "s.json", spec)
	return h.env.render(&bytes.Buffer{}, o)
}

func TestArtifactRenderKeyProject(t *testing.T) {
	h := newArtifactHarness(t)
	first := renderView(t, h, lockSpec("technical"), ArtifactRenderOptions{Key: "daily"})
	h.origin.ProjectDir = "/other/proj"
	spec := strings.Replace(lockSpec("poster"), "{", `{"compare":"previous",`, 1)
	for _, restyle := range []bool{false, true} {
		h.errBuf.Reset()
		err := renderErr(t, h, spec, ArtifactRenderOptions{Key: "daily", Restyle: restyle})
		if err == nil || !strings.Contains(err.Error(), "choose another key") || strings.Contains(err.Error(), first.ID) || strings.Contains(h.errBuf.String(), "compare:") {
			t.Fatalf("restyle=%v: %v, stderr=%s", restyle, err, h.errBuf.String())
		}
	}
	if got, err := h.env.store().Get(first.ID); err != nil || got.Latest() != 1 {
		t.Fatalf("foreign revision changed: %+v, %v", got, err)
	}
	renderView(t, h, spec, ArtifactRenderOptions{Update: first.ID})
}

func TestArtifactRenderStyleLock(t *testing.T) {
	h := newArtifactHarness(t)
	first := renderView(t, h, lockSpec("technical"), ArtifactRenderOptions{Key: "daily"})
	if !strings.Contains(h.errBuf.String(), "style lock: skipped, there is no previous revision") {
		t.Errorf("no first-publish note: %q", h.errBuf.String())
	}

	// The same style passes.
	renderView(t, h, lockSpec("technical"), ArtifactRenderOptions{Key: "daily"})

	err := renderErr(t, h, lockSpec("poster"), ArtifactRenderOptions{Key: "daily"})
	want := `this page is published as shape "briefing", style "technical" (rev 2); a keyed page keeps them. Got shape "briefing", style "poster". Pass --restyle to change it`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %s", err, want)
	}
	// A different shape is refused too, and nothing was published.
	if err := renderErr(t, h, `{"shape":"story","theme":{"style":"technical"},"title":"Daily","blocks":[{"type":"text","text":"x"}]}`, ArtifactRenderOptions{Key: "daily"}); err == nil || !strings.Contains(err.Error(), `Got shape "story"`) {
		t.Errorf("shape change err = %v", err)
	}
	if got, _ := h.env.store().Get(first.ID); got.Latest() != 2 {
		t.Errorf("latest = %d, want 2", got.Latest())
	}

	// header, accent, density and width are not locked.
	renderView(t, h, strings.Replace(lockSpec("technical"), `"technical"}`, `"technical","accent":"teal","density":"compact"}`, 1), ArtifactRenderOptions{Key: "daily"})

	v := renderView(t, h, lockSpec("poster"), ArtifactRenderOptions{Key: "daily", Restyle: true})
	if len(v.Revs) != 4 {
		t.Errorf("revs = %d, want 4", len(v.Revs))
	}
	// The new style is the lock from now on.
	if err := renderErr(t, h, lockSpec("technical"), ArtifactRenderOptions{Key: "daily"}); err == nil {
		t.Error("restyled page accepted its old style")
	}
}

func TestArtifactRenderStyleLockDefaultsToQuiet(t *testing.T) {
	// A page published before theme.style resolves to quiet.
	h := newArtifactHarness(t)
	renderView(t, h, lockSpec(""), ArtifactRenderOptions{Key: "daily"})
	renderView(t, h, lockSpec("quiet"), ArtifactRenderOptions{Key: "daily"})
	if err := renderErr(t, h, lockSpec("memo"), ArtifactRenderOptions{Key: "daily"}); err == nil {
		t.Error("style change accepted")
	}
}

func TestArtifactRenderStyleLockSkipsNonKitPage(t *testing.T) {
	h := newArtifactHarness(t)
	html := filepath.Dir(writeTmp(t, "index.html", "<html><body>hand written</body></html>"))
	src, err := h.env.source(html)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.env.store().PutByKey("daily",
		artifacts.AddOptions{Source: src, Title: "Hand", Kind: artifacts.KindHTML, Entry: "index.html", Origin: h.env.origin()},
		artifacts.UpdateOptions{Source: src, Title: "Hand"}); err != nil {
		t.Fatal(err)
	}
	renderView(t, h, lockSpec("poster"), ArtifactRenderOptions{Key: "daily"})
	if !strings.Contains(h.errBuf.String(), "style lock: skipped, revision 1: not a kit page") {
		t.Errorf("stderr = %q", h.errBuf.String())
	}
}

func TestArtifactRenderUpdateNotLocked(t *testing.T) {
	h := newArtifactHarness(t)
	first := renderView(t, h, lockSpec("technical"), ArtifactRenderOptions{})
	v := renderView(t, h, lockSpec("poster"), ArtifactRenderOptions{Update: first.ID})
	if len(v.Revs) != 2 {
		t.Errorf("revs = %d, want 2", len(v.Revs))
	}
}

func TestArtifactRenderRestyleNeedsKey(t *testing.T) {
	h := newArtifactHarness(t)
	for name, o := range map[string]ArtifactRenderOptions{
		"no key":  {Restyle: true},
		"out":     {Restyle: true, Out: "x.html"},
		"update":  {Restyle: true, Update: "abc"},
		"key+out": {Restyle: true, Key: "k", Out: "x.html"},
	} {
		t.Run(name, func(t *testing.T) {
			err := renderErr(t, h, lockSpec(""), o)
			if err == nil || !strings.Contains(err.Error(), "--restyle") && !strings.Contains(err.Error(), "--out") && !strings.Contains(err.Error(), "--key") {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestArtifactRenderJSONWarningLevel(t *testing.T) {
	h := newArtifactHarness(t)
	spec := `{"shape":"briefing","title":"T","scope":"` + strings.Repeat("w ", 13) + `","theme":{"style":"memo","accent":"teal"},"blocks":[{"type":"text","text":"x"},{"type":"sources","items":[{"label":"a","url":"https://example.com"}]}]}`
	var out bytes.Buffer
	if err := h.env.render(&out, ArtifactRenderOptions{Path: writeTmp(t, "s.json", spec), Out: t.TempDir() + "/o.html", JSON: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"level": "warning"`) && !strings.Contains(out.String(), `"level":"warning"`) {
		t.Errorf("no warning level in %s", out.String())
	}
	if !strings.Contains(out.String(), "hint") {
		t.Errorf("no hint level in %s", out.String())
	}
	e := h.errBuf.String()
	if !strings.Contains(e, "warning: scope: ") || !strings.Contains(e, "hint: theme.accent: memo has no accent") {
		t.Errorf("stderr = %q", e)
	}
}
