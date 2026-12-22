package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/artifactbrand"
	"github.com/blsmth/agentctl/internal/artifactkit"
	"github.com/blsmth/agentctl/internal/artifacts"
)

// ArtifactRenderOptions are the flags of `agentctl artifact render`.
type ArtifactRenderOptions struct {
	Path, Title, Description, Update, Note, Out string
	// Key publishes under a stable key: create the artifact the first time, add
	// a revision on every later run.
	Key string
	// Brand names a brand profile; it overrides the spec's "brand".
	Brand               string
	NoNotify, Pin, JSON bool
	// Restyle lets a --key render change the shape or style the page was
	// published with (otherwise refused). It is not approval-gated.
	Restyle bool
}

// RunArtifactRender validates a kit spec, builds its page and publishes it.
func RunArtifactRender(w io.Writer, o ArtifactRenderOptions) error {
	return defaultArtifactEnv.render(w, o)
}

// render builds the HTML for a spec file and hands it to the same add/update
// code path as `artifact add` / `artifact update`. An invalid spec is never
// published; with Out the page is only written to a file.
func (e artifactEnv) render(w io.Writer, o ArtifactRenderOptions) error {
	switch {
	case o.Out != "" && o.Update != "":
		return errors.New("--out only writes the file; it cannot be combined with --update")
	case o.Key != "" && o.Update != "":
		return errors.New("--key finds the artifact itself; it cannot be combined with --update")
	case o.Key != "" && o.Out != "":
		return errors.New("--out only writes the file; it cannot be combined with --key")
	case o.Key != "" && !artifacts.ValidKey(o.Key):
		return fmt.Errorf("invalid --key %q: use 1-64 characters of a-z, 0-9, '.', '_' or '-', starting with a letter or digit", o.Key)
	case o.Restyle && o.Out != "":
		return errors.New("--restyle changes a published page's style; it cannot be combined with --out")
	case o.Restyle && o.Key == "":
		return errors.New("--restyle changes a keyed page's shape or style; it needs --key")
	case o.Note != "" && o.Update == "" && o.Key == "":
		return errors.New("--note describes a revision; it needs --update <id> or --key")
	case o.Update != "" && (o.Pin || o.NoNotify || o.Description != ""):
		return newOnlyFlagsError(o)
	}
	data, err := e.readSpec(o.Path)
	if err != nil {
		return err
	}
	// _meta is render's own field. Whatever the spec carries (a forgery, or a
	// page's embedded spec being republished) is dropped before validation and
	// replaced by the stamp, so the author's values are never used.
	if stripped, had := artifactkit.WithoutMeta(data); had {
		data = stripped
		fmt.Fprintln(e.errw, "warning: _meta: ignored; render stamps it")
	}
	if errs := artifactkit.Validate(data); errs != nil {
		return errs
	}
	warnings := artifactkit.LintWithBrand(data, o.Brand)
	for _, wn := range warnings {
		fmt.Fprintf(e.errw, "%s: %s\n", wn.Level, wn)
	}
	if !o.JSON {
		return e.renderPage(w, o, data)
	}
	var buf bytes.Buffer
	if err := e.renderPage(&buf, o, data); err != nil {
		return err
	}
	return writeWithWarnings(w, buf.Bytes(), warnings)
}

// writeWithWarnings adds a "warnings" array to the JSON object in out.
func writeWithWarnings(w io.Writer, out []byte, warnings []artifactkit.Warning) error {
	var obj map[string]any
	if err := json.Unmarshal(out, &obj); err != nil {
		return fmt.Errorf("adding warnings to JSON output: %w", err)
	}
	if warnings == nil {
		warnings = []artifactkit.Warning{}
	}
	obj["warnings"] = warnings
	return writeJSON(w, obj)
}

// renderPage resolves images, builds the page and publishes or writes it.
func (e artifactEnv) renderPage(w io.Writer, o ArtifactRenderOptions, data []byte) error {
	data, err := resolveSpecImages(data, o.Path)
	if err != nil {
		return err
	}
	var origin artifacts.Origin
	if o.Key != "" {
		origin = e.origin()
	}
	if o.Out == "" {
		meta, prev, err := e.nextMeta(o, origin)
		if err != nil {
			return err
		}
		if o.Key != "" && !o.Restyle {
			if err := e.checkStyleLock(data, prev); err != nil {
				return err
			}
		}
		if artifactkit.WantsCompare(data) {
			var cmp artifactkit.Meta
			var notes []string
			data, cmp, notes = e.compareWithPrevious(data, prev)
			for _, n := range notes {
				fmt.Fprintln(e.errw, n)
			}
			meta.Compare, meta.Sparks, meta.Tables = cmp.Compare, cmp.Sparks, cmp.Tables
		}
		if data, err = artifactkit.WithMeta(data, meta); err != nil {
			return err
		}
	}
	if o.Out != "" && artifactkit.WantsCompare(data) {
		fmt.Fprintln(e.errw, "compare: skipped, --out publishes nothing and has no previous revision")
	}
	brandName := o.Brand
	if brandName == "" {
		brandName = artifactkit.SpecBrand(data)
	}
	var brand *artifactbrand.Brand
	if brandName != "" {
		b, err := artifactbrand.Load(brandName)
		if err != nil {
			return err
		}
		brand = &b
	}
	page, err := artifactkit.RenderBranded(data, brand)
	if err != nil {
		return err
	}
	title := o.Title
	if title == "" {
		title = page.Title
	}
	if o.Out == "" && int64(len(page.HTML)) > artifacts.MaxRevBytes {
		return fmt.Errorf("rendered page is %d MB, over the %d MB artifact limit; use fewer or smaller images", len(page.HTML)>>20, artifacts.MaxRevBytes>>20)
	}
	if o.Out != "" {
		return writeRendered(w, o.Out, page.HTML, title, o.JSON)
	}
	if o.Update != "" {
		cur, err := e.store().Get(o.Update)
		if err != nil {
			return err
		}
		if cur.Kind != artifacts.KindHTML {
			return fmt.Errorf("artifact %s is a %s artifact; render publishes html", cur.ID, cur.Kind)
		}
	}
	pub := e
	pub.stdin = bytes.NewReader(page.HTML)
	if o.Key != "" {
		return pub.putByKey(w, o, title, origin)
	}
	if o.Update != "" {
		return pub.update(w, ArtifactUpdateOptions{ID: o.Update, Path: "-", Note: o.Note, Title: title, JSON: o.JSON})
	}
	return pub.add(w, ArtifactAddOptions{
		Path: "-", Title: title, Description: o.Description, Kind: artifacts.KindHTML, Entry: "index.html",
		Pin: o.Pin, NoNotify: o.NoNotify, JSON: o.JSON,
	})
}

// prevRevision is the latest stored revision a render is about to follow.
type prevRevision struct {
	id, entry string
	rev       int
}

// previousSpec reads the embedded spec of the revision a render follows. The
// error text says why it could not, for a "skipped" note.
func (e artifactEnv) previousSpec(prev *prevRevision) ([]byte, error) {
	c, err := e.store().Open(prev.id, prev.rev, prev.entry)
	if err != nil {
		return nil, fmt.Errorf("cannot open revision %d: %v", prev.rev, err)
	}
	defer c.Close()
	page, err := io.ReadAll(io.LimitReader(c, artifacts.MaxRevBytes+1))
	if err != nil || int64(len(page)) > artifacts.MaxRevBytes {
		return nil, fmt.Errorf("cannot read revision %d", prev.rev)
	}
	spec, err := artifactkit.SpecFromPage(page)
	if err != nil {
		return nil, fmt.Errorf("revision %d: %v", prev.rev, err)
	}
	return spec, nil
}

// checkStyleLock refuses a keyed render whose shape or theme.style differs from
// the revision it follows; the previous revision's embedded spec is the lock,
// so there is no stored state. With no previous revision, a previous page that
// is not a kit page or whose spec does not parse, it only prints a note.
func (e artifactEnv) checkStyleLock(data []byte, prev *prevRevision) error {
	if prev == nil {
		fmt.Fprintln(e.errw, "style lock: skipped, there is no previous revision")
		return nil
	}
	old, err := e.previousSpec(prev)
	if err != nil {
		fmt.Fprintf(e.errw, "style lock: skipped, %v\n", err)
		return nil
	}
	oldShape, oldStyle := artifactkit.StyleOf(old)
	shape, style := artifactkit.StyleOf(data)
	if shape == oldShape && style == oldStyle {
		return nil
	}
	return fmt.Errorf("this page is published as shape %q, style %q (rev %d); a keyed page keeps them. Got shape %q, style %q. Pass --restyle to change it",
		oldShape, oldStyle, prev.rev, shape, style)
}

// compareWithPrevious applies artifactkit.Compare against the latest stored
// revision. With no previous revision, or one that is not a kit page, it
// returns the spec unchanged and a note saying why.
func (e artifactEnv) compareWithPrevious(data []byte, prev *prevRevision) ([]byte, artifactkit.Meta, []string) {
	if prev == nil {
		return data, artifactkit.Meta{}, []string{"compare: skipped, there is no previous revision"}
	}
	spec, err := e.previousSpec(prev)
	if err != nil {
		return data, artifactkit.Meta{}, []string{fmt.Sprintf("compare: skipped, %v", err)}
	}
	return artifactkit.Compare(data, spec, prev.rev)
}

// nextMeta is the revision stamp for the page about to be published: rev 1 for
// a new artifact, the latest revision plus one for --update and an existing
// --key artifact. For the latter two it also returns the revision being
// followed (nil for a new artifact), which compare reads.
//
// The latest revision is read here, before the write, and the store lock is
// only taken later by the write itself. Two concurrent renders of one key can
// therefore stamp the same number; that is accepted rather than changing
// internal/artifacts (tamper-guarded) to stamp under its lock.
func (e artifactEnv) nextMeta(o ArtifactRenderOptions, origin artifacts.Origin) (artifactkit.Meta, *prevRevision, error) {
	m := artifactkit.Meta{Rev: 1, Note: o.Note, Published: time.Now().UTC()}
	var prev *prevRevision
	follow := func(cur artifacts.Meta) {
		if cur.Latest() > 0 {
			m.Rev = cur.Latest() + 1
			prev = &prevRevision{id: cur.ID, entry: cur.Entry, rev: cur.Latest()}
		}
	}
	switch {
	case o.Update != "":
		cur, err := e.store().Get(o.Update)
		if err != nil {
			return m, nil, err
		}
		follow(cur)
	case o.Key != "":
		all, err := e.store().List(artifacts.Filter{})
		if err != nil {
			return m, nil, err
		}
		for _, cur := range all {
			if cur.Key == o.Key {
				if err := cur.CheckKeyProject(origin); err != nil {
					return m, nil, err
				}
				follow(cur)
				break
			}
		}
	}
	if m.Rev == 1 && o.Update == "" {
		// A new artifact has no earlier revision for a note to describe.
		m.Note = ""
	}
	return m, prev, nil
}

// putByKey is the --key path: create on the first run, add a revision after.
// --pin, --no-notify and --description only matter when it creates; scripts
// pass them on every run, so a revision ignores them. --note only applies to a
// revision.
func (e artifactEnv) putByKey(w io.Writer, o ArtifactRenderOptions, title string, origin artifacts.Origin) error {
	src, err := e.source("-")
	if err != nil {
		return err
	}
	m, created, err := e.store().PutByKey(o.Key,
		artifacts.AddOptions{
			Source: src, Title: title, Description: o.Description, Kind: artifacts.KindHTML, Entry: "index.html",
			Pin: o.Pin, NoNotify: o.NoNotify, Origin: origin,
		},
		artifacts.UpdateOptions{Source: src, Note: o.Note, Title: title})
	if err != nil {
		return err
	}
	if created {
		return e.report(w, m, "Published", o.JSON)
	}
	return e.report(w, m, "Updated", o.JSON)
}

// pageOverheadBytes is room reserved for kit.css, kit.js and the rest of the
// spec when capping inlined images against artifacts.MaxRevBytes.
const pageOverheadBytes = 1 << 20

// resolveSpecImages inlines local image files as data: URIs. Relative paths
// resolve against the spec file's directory, or the working directory when the
// spec came from stdin. The image budget is the lesser of the kit's own cap and
// what still fits in one artifact revision after base64 (4/3) expansion.
func resolveSpecImages(data []byte, specPath string) ([]byte, error) {
	base := "."
	if specPath != "-" {
		base = filepath.Dir(specPath)
	}
	budget := (artifacts.MaxRevBytes - pageOverheadBytes) * 3 / 4
	return artifactkit.ResolveImages(data, base, budget)
}

func (e artifactEnv) readSpec(p string) ([]byte, error) {
	switch p {
	case "":
		return nil, errors.New("a spec .json file (or - for stdin) is required")
	case "-":
		data, err := io.ReadAll(e.stdin)
		if err != nil {
			return nil, fmt.Errorf("reading spec from stdin: %w", err)
		}
		return data, nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("reading spec: %w", err)
	}
	return data, nil
}

func writeRendered(w io.Writer, out string, html []byte, title string, jsonOut bool) error {
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return fmt.Errorf("creating output directory: %w", err)
	}
	if err := os.WriteFile(out, html, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", out, err)
	}
	if jsonOut {
		return writeJSON(w, map[string]any{"out": out, "title": title, "bytes": len(html), "published": false})
	}
	_, err := fmt.Fprintf(w, "Wrote %q to %s (not published)\n", title, out)
	return err
}

// newOnlyFlagsError names the new-artifact-only flags passed with --update.
func newOnlyFlagsError(o ArtifactRenderOptions) error {
	var flags []string
	if o.Pin {
		flags = append(flags, "--pin")
	}
	if o.NoNotify {
		flags = append(flags, "--no-notify")
	}
	if o.Description != "" {
		flags = append(flags, "--description")
	}
	verb, pron := "applies", "it"
	if len(flags) > 1 {
		verb, pron = "apply", "they"
	}
	return fmt.Errorf("%s %s to a new artifact; %s cannot be combined with --update", strings.Join(flags, ", "), verb, pron)
}

// RunArtifactBlocks prints the block reference generated from the kit schema:
// every block on one line, or one block field by field.
func RunArtifactBlocks(w io.Writer, typ string) error {
	if typ == "" {
		_, err := io.WriteString(w, artifactkit.Cheatsheet())
		return err
	}
	help, err := artifactkit.BlockHelp(typ)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, help)
	return err
}
