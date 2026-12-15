package artifactkit

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	kit "github.com/blsmth/agentctl/plugin/skills/artifacts/kit"
)

var styleNames = []string{"editorial", "technical", "poster", "memo"}

// styleLook returns the declarations of one look group in kit.css: the light
// block, or the one inside prefers-color-scheme: dark.
func styleLook(t *testing.T, style string, dark bool) map[string]string {
	t.Helper()
	sel := `:root\[data-style=` + style + `\]:not\(\[data-light\]\):not\(\[data-dark\]\)`
	re := regexp.MustCompile(`(?s)` + sel + `\{(.*?)\}`)
	if dark {
		re = regexp.MustCompile(`(?s)@media\(prefers-color-scheme:dark\)\{` + sel + `\{(.*?)\}\}`)
	}
	out := map[string]string{}
	m := re.FindStringSubmatch(kit.CSS)
	if m == nil {
		return out
	}
	for decl := range strings.SplitSeq(m[1], ";") {
		if name, val, ok := strings.Cut(strings.TrimSpace(decl), ":"); ok {
			out[name] = val
		}
	}
	return out
}

// TestThemeStylesContrast resolves every preset through kit.css in both
// schemes and checks the text colours against --bg and --card at 4.5:1, and
// --on-accent against the six accents and the preset's own accent.
func TestThemeStylesContrast(t *testing.T) {
	_, light := lightTokens()
	_, darkOver := tokens(darkBlockRE)
	dark := map[string]string{}
	for k, v := range light {
		dark[k] = v
	}
	for k, v := range darkOver {
		dark[k] = v
	}
	resolve := func(vals map[string]string, tok string) string {
		v := vals[tok]
		if name, ok := strings.CutPrefix(v, "var("); ok {
			v = vals[strings.TrimSuffix(name, ")")]
		}
		return fullHex(v)
	}
	for _, style := range append([]string{""}, styleNames...) {
		for scheme, base := range map[string]map[string]string{"light": light, "dark": dark} {
			vals := map[string]string{}
			for k, v := range base {
				vals[k] = v
			}
			if style != "" {
				for k, v := range styleLook(t, style, false) {
					vals[k] = v
				}
				if scheme == "dark" {
					for k, v := range styleLook(t, style, true) {
						vals[k] = v
					}
				}
				if vals["--accent"] == "var(--fg)" {
					vals["--accent"] = vals["--fg"]
				}
			}
			name := style + "/" + scheme
			for _, tok := range []string{"--fg", "--ink2", "--muted", "--accent", "--good", "--warn", "--bad"} {
				for _, bgTok := range []string{"--bg", "--card"} {
					if r := contrastRatio(resolve(vals, tok), resolve(vals, bgTok)); r < 4.5 {
						t.Errorf("%s: %s %s on %s %s: %.2f:1, need 4.5:1", name, tok, resolve(vals, tok), bgTok, resolve(vals, bgTok), r)
					}
				}
			}
			// the ask chip and the open decisions box sit on a warn tint over the page colour
			tint := mixHex(resolve(vals, "--warn"), resolve(vals, "--bg"), 0.08)
			if r := contrastRatio(resolve(vals, "--warn"), tint); r < 4.5 {
				t.Errorf("%s: --warn %s on its 8%% tint %s: %.2f:1, need 4.5:1", name, resolve(vals, "--warn"), tint, r)
			}
			// diff lines: the added and removed text on its 12% tint over the code card
			for _, tok := range []string{"--good", "--bad"} {
				text := resolve(vals, tok)
				if tok == "--good" {
					text = mixHex(text, resolve(vals, "--fg"), 0.75) // kit.css: pre.code .ln.add
				}
				tintBG := mixHex(resolve(vals, tok), resolve(vals, "--card"), 0.12)
				if r := contrastRatio(text, tintBG); r < 4.5 {
					t.Errorf("%s: diff %s text %s on %s: %.2f:1, need 4.5:1", name, tok, text, tintBG, r)
				}
			}
			accents := []string{"--accent", "--c1", "--c2", "--c3", "--c4", "--c5", "--c6-ink"}
			for _, tok := range accents {
				if r := contrastRatio(resolve(vals, "--on-accent"), resolve(vals, tok)); r < 4.5 {
					t.Errorf("%s: --on-accent %s on %s %s: %.2f:1, need 4.5:1", name, resolve(vals, "--on-accent"), tok, resolve(vals, tok), r)
				}
			}
		}
	}
}

// TestThemeStyleLookSkipsBrand: a look group (palette, accent, fonts) must not
// apply on a branded page, which pins data-light or data-dark.
func TestThemeStyleLookSkipsBrand(t *testing.T) {
	for line := range strings.SplitSeq(kit.CSS, "\n") {
		if !strings.Contains(line, "--bg:") && !strings.Contains(line, "--accent:") && !strings.Contains(line, "--font:") {
			continue
		}
		if strings.Contains(line, ":root[data-style") && !strings.Contains(line, ":not([data-light]):not([data-dark])") {
			t.Errorf("a style rule sets palette tokens but does not skip branded pages: %s", line)
		}
	}
}

func TestOnAccent(t *testing.T) {
	for _, tc := range []struct{ accent, want string }{
		{"#2563eb", "#fff"}, {"#6ea8ff", "#0f1216"}, {"#fff", "#0f1216"}, {"#000", "#fff"},
		{"#1d4ed8", "#fff"}, {"#fbbf24", "#0f1216"}, {"nonsense", "#fff"},
	} {
		if got := onAccent(tc.accent); got != tc.want {
			t.Errorf("onAccent(%s) = %s, want %s", tc.accent, got, tc.want)
		}
	}
}

// TestBrandCSSOnAccentAndLabelFont: a branded page picks its own --on-accent
// from the brand accent and sends labels to the brand typeface.
func TestBrandCSSOnAccentAndLabelFont(t *testing.T) {
	b := testBrand() // accent #1d4ed8
	css := brandCSS(b)
	for _, want := range []string{"--on-accent:#fff;", "--font-label:var(--font);"} {
		if !strings.Contains(css, want) {
			t.Errorf("brand css lacks %s", want)
		}
	}
	b.Colors.Accent = "#fbbf24"
	if css := brandCSS(b); !strings.Contains(css, "--on-accent:#0f1216;") {
		t.Error("a light yellow accent should take dark text")
	}
}

// TestQuietDefaultsKeepTodaysLook: with no theme.style the title tokens must
// resolve to the literals h1 and .sec-title used before presets existed.
func TestQuietDefaultsKeepTodaysLook(t *testing.T) {
	_, light := lightTokens()
	for tok, want := range map[string]string{"--title-w": "680", "--title-ls": "-.022em", "--title-lh": "1.15", "--font-title": "var(--font)"} {
		if light[tok] != want {
			t.Errorf("%s = %q, want %q", tok, light[tok], want)
		}
	}
	for _, want := range []string{"font-weight:var(--title-w);letter-spacing:var(--title-ls)", ".sec-title{font-family:var(--font-title);"} {
		if !strings.Contains(kit.CSS, want) {
			t.Errorf("kit.css lacks %s", want)
		}
	}
}

// TestMemoIgnoresAccent: memo has no accent, so a theme.accent must not
// recolour it. The memo+accent rule has to come after, and out-specify, the
// data-accent rules.
func TestMemoIgnoresAccent(t *testing.T) {
	const rule = ":root[data-style=memo][data-accent]:not([data-light]):not([data-dark]){--accent:var(--fg);--info:var(--ink2)}"
	i := strings.Index(kit.CSS, rule)
	if i < 0 {
		t.Fatal("kit.css has no memo+accent rule")
	}
	if last := strings.LastIndex(kit.CSS, ":root[data-accent=slate]"); i < last {
		t.Error("the memo+accent rule must follow the data-accent rules")
	}
}

// mixHex is color-mix(in srgb, a pct%, b) for two #rrggbb colours.
func mixHex(a, b string, pct float64) string {
	ch := func(h string, i int) float64 {
		n, _ := strconv.ParseUint(h[i:i+2], 16, 8)
		return float64(n)
	}
	out := "#"
	for _, i := range []int{1, 3, 5} {
		out += fmt.Sprintf("%02x", int(math.Round(ch(a, i)*pct+ch(b, i)*(1-pct))))
	}
	return out
}
