package artifactkit

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	kit "github.com/blsmth/agentctl/plugin/skills/artifacts/kit"
)

func relLuminance(hex string) float64 {
	ch := func(i int) float64 {
		n, _ := strconv.ParseUint(hex[i:i+2], 16, 8)
		c := float64(n) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(1) + 0.7152*ch(3) + 0.0722*ch(5)
}

func contrastRatio(a, b string) float64 {
	la, lb := relLuminance(a), relLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// fullHex expands #rgb to #rrggbb.
func fullHex(h string) string {
	if len(h) == 4 {
		return "#" + strings.Repeat(string(h[1]), 2) + strings.Repeat(string(h[2]), 2) + strings.Repeat(string(h[3]), 2)
	}
	return h
}

// TestThemeAccentsContrast resolves each theme.accent through kit.css (the
// data-accent rule, then the token it names) in both schemes and checks it
// against --bg and --card at 4.5:1, the AA ratio for text.
func TestThemeAccentsContrast(t *testing.T) {
	_, light := lightTokens()
	_, darkOver := tokens(darkBlockRE)
	dark := map[string]string{}
	for k, v := range light {
		dark[k] = v
	}
	for k, v := range darkOver {
		dark[k] = v
	}
	rule := regexp.MustCompile(`:root\[data-accent=(\w+)\]:not\(\[data-light\]\):not\(\[data-dark\]\)\{--accent:var\((--[\w-]+)\);--info:var\((--[\w-]+)\)\}`)
	got := map[string]string{}
	for _, m := range rule.FindAllStringSubmatch(kit.CSS, -1) {
		if m[2] != m[3] {
			t.Errorf("accent %s sets --accent to %s but --info to %s", m[1], m[2], m[3])
		}
		got[m[1]] = m[2]
	}
	if len(got) != len(themeAccents) {
		t.Fatalf("kit.css maps %d accents, the schema has %d: %v", len(got), len(themeAccents), got)
	}
	for _, name := range themeAccents {
		tok, ok := got[name]
		if !ok {
			t.Errorf("kit.css has no data-accent=%s rule", name)
			continue
		}
		for scheme, vals := range map[string]map[string]string{"light": light, "dark": dark} {
			fg := fullHex(vals[tok])
			for _, bgTok := range []string{"--bg", "--card"} {
				bg := fullHex(vals[bgTok])
				if r := contrastRatio(fg, bg); r < 4.5 {
					t.Errorf("accent %s (%s=%s) on %s %s in %s: %.2f:1, need 4.5:1", name, tok, fg, bgTok, bg, scheme, r)
				}
			}
		}
	}
	// the chart colour itself stays as it was: only the accent uses the lighter-on-card slate
	if light["--c6"] != "#64748b" || light["--c6-ink"] != "#5b6b82" {
		t.Errorf("slate tokens changed: --c6=%s --c6-ink=%s", light["--c6"], light["--c6-ink"])
	}
}

// TestThemeAccentIgnoredOnBrand: a branded page pins data-light or data-dark,
// and every accent rule excludes both, so the brand accent wins.
func TestThemeAccentIgnoredOnBrand(t *testing.T) {
	for _, line := range strings.Split(kit.CSS, "\n") {
		if strings.HasPrefix(line, ":root[data-accent=") && !strings.Contains(line, ":not([data-light]):not([data-dark])") {
			t.Errorf("accent rule does not skip branded pages: %s", line)
		}
	}
}

func TestValidateThemeAndBreakBefore(t *testing.T) {
	const src = `{"type":"sources","items":[{"label":"x"}]}`
	for _, tc := range []struct {
		name, spec, wantPath string
	}{
		{"ok", `{"kind":"report","title":"t","theme":{"accent":"slate","density":"compact","width":"wide"},"blocks":[{"type":"text","text":"x","break_before":true},` + src + `]}`, ""},
		{"empty theme", `{"kind":"report","title":"t","theme":{},"blocks":[{"type":"text","text":"x"},` + src + `]}`, ""},
		{"bad width", `{"kind":"report","title":"t","theme":{"width":"huge"},"blocks":[{"type":"text","text":"x"},` + src + `]}`, "theme.width"},
		{"bad density", `{"kind":"report","title":"t","theme":{"density":"tight"},"blocks":[{"type":"text","text":"x"},` + src + `]}`, "theme.density"},
		{"theme not object", `{"kind":"report","title":"t","theme":"teal","blocks":[{"type":"text","text":"x"},` + src + `]}`, "theme"},
		{"section break", `{"kind":"report","title":"t","blocks":[{"type":"text","text":"x"},{"type":"section","title":"S","break_before":true},` + src + `]}`, ""},
		{"break with half", `{"kind":"report","title":"t","blocks":[{"type":"text","text":"x","span":"half","break_before":true},` + src + `]}`, "blocks[0].break_before"},
		{"break not bool", `{"kind":"report","title":"t","blocks":[{"type":"text","text":"x","break_before":"yes"},` + src + `]}`, "blocks[0].break_before"},
		{"break false with tab ok", `{"kind":"report","title":"t","blocks":[{"type":"text","title":"A","text":"x","tab":"A","break_before":false},{"type":"text","title":"B","text":"x","tab":"B"},` + src + `]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := Validate([]byte(tc.spec))
			if tc.wantPath == "" {
				if len(errs) != 0 {
					t.Fatalf("unexpected errors: %v", errs)
				}
				return
			}
			for _, e := range errs {
				if e.Path == tc.wantPath {
					return
				}
			}
			t.Fatalf("no error at %s: %v", tc.wantPath, errs)
		})
	}
}

// TestStaleHidingScopedToBanner: the page-head banner is the only `.stale`
// that print and branded pages hide. A stale table cell (td.stale) and a
// stale row card (.rowcard .stale) are data and must still show.
func TestStaleHidingScopedToBanner(t *testing.T) {
	seen := 0
	for _, line := range strings.Split(kit.CSS, "\n") {
		if !strings.Contains(line, ".stale") {
			continue
		}
		seen++
		banner := strings.Contains(line, ".page-head .stale") || strings.Contains(line, ".head-stale .stale")
		cell := strings.Contains(line, "td.stale") || strings.Contains(line, ".rowcard .stale")
		if cell && banner {
			t.Errorf("rule mixes the banner and a cell: %s", line)
		}
		for _, sel := range strings.Split(strings.SplitN(line, "{", 2)[0], ",") {
			sel = strings.TrimSpace(sel)
			if !strings.Contains(sel, ".stale") || strings.HasPrefix(sel, "td.stale") || strings.HasPrefix(sel, ".rowcard .stale") {
				continue
			}
			if !bannerSelector(sel) {
				t.Errorf("selector %q reaches table cells: scope it to .page-head .stale (%s)", sel, line)
			}
		}
		if strings.Contains(line, "display:none") && cell {
			t.Errorf("a cell is hidden: %s", line)
		}
	}
	if seen < 4 {
		t.Errorf("found %d .stale rules, expected the banner, branded, print and cell rules", seen)
	}
}

// bannerSelector reports whether sel ends in a header's stale banner: the
// standard header or one of the variants, or the band's banner in main.
func bannerSelector(sel string) bool {
	for _, tail := range []string{".page-head .stale", ".head-compact .stale", ".head-masthead .stale", ".head-memo .stale", ".head-stale .stale"} {
		if strings.HasSuffix(sel, tail) {
			return true
		}
	}
	return false
}
