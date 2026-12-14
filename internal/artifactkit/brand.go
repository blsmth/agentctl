package artifactkit

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/artifactbrand"
	"github.com/blsmth/agentctl/plugin/skills/artifacts/kit"
)

// SpecBrand returns the top-level "brand" of a spec, or "" when it is unset or
// the spec is not a JSON object. It does not validate.
func SpecBrand(data []byte) string {
	var top struct {
		Brand string `json:"brand"`
	}
	_ = json.Unmarshal(data, &top)
	return top.Brand
}

// Brand chrome is built here, in Go with escaped text, rather than by kit.js:
// it needs no script, so it also shows in print and when the spec fails to
// render, and the logo and firm name never depend on the spec JSON.
const brandChromeCSS = `.brand-bar{max-width:var(--max);margin:0 auto;padding:16px 16px 0;display:flex;align-items:center;gap:12px}
.brand-logo{display:block;width:auto;height:auto;max-width:200px;max-height:44px}
.brand-firm{font-weight:650;font-size:1.1rem}
h1,.sec-title,.block>h2,.block>h3,details.collapsible>summary{color:var(--accent)}
.sec details.collapsible>summary{color:inherit}
.brand-foot{max-width:var(--max);margin:8px auto 0;padding:16px;border-top:1px solid var(--line);color:var(--muted);font-size:.8rem}
@media print{.brand-bar,.brand-foot{max-width:none;padding-left:0;padding-right:0}.brand-foot{break-inside:avoid}}
`

// darkPrintCSS keeps a dark brand dark in print and PDF export: kit.css's
// print rules paint html and body white, and Chrome drops backgrounds unless
// asked to keep them.
const darkPrintCSS = `html,body{-webkit-print-color-adjust:exact;print-color-adjust:exact}
@media print{html,body{background:var(--bg)}}
`

var (
	rootBlockRE = regexp.MustCompile(`(?s):root\{(.*?)\}`)
	darkBlockRE = regexp.MustCompile(`(?s)@media\(prefers-color-scheme:dark\)\{:root\{(.*?)\}\}`)
)

// isDark reports whether the brand pins the dark palette.
func isDark(b *artifactbrand.Brand) bool { return b.Scheme == artifactbrand.SchemeDark }

// tokens parses the declarations of the first match of re in kit.css as
// ordered name/value pairs, without color-scheme.
func tokens(re *regexp.Regexp) (names []string, vals map[string]string) {
	vals = map[string]string{}
	m := re.FindStringSubmatch(kit.CSS)
	if m == nil {
		return nil, vals
	}
	for _, decl := range strings.Split(m[1], ";") {
		name, val, ok := strings.Cut(strings.TrimSpace(decl), ":")
		if !ok || name == "color-scheme" {
			continue
		}
		names = append(names, name)
		vals[name] = val
	}
	return names, vals
}

// layoutToken reports whether a kit.css token is not part of the brandable
// palette: sizes, measure, spacing, radii and widths. A brand sheet restating
// them would sit after kit.css's responsive and print overrides and cancel them.
func layoutToken(name string) bool {
	for _, p := range []string{"--fs-", "--measure", "--sp-", "--title-", "--r", "--gap", "--tap", "--max", "--w-"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// lightTokens returns kit.css's first :root block (the light palette).
func lightTokens() ([]string, map[string]string) { return tokens(rootBlockRE) }

// brandTokens returns the palette a brand pins. The dark block holds only the
// colours, so the rest (radii, fonts) come from the light block.
func brandTokens(b *artifactbrand.Brand) ([]string, map[string]string) {
	names, vals := lightTokens()
	if !isDark(b) {
		return names, vals
	}
	_, dark := tokens(darkBlockRE)
	for k, v := range dark {
		vals[k] = v
	}
	return names, vals
}

// brandCSS builds the stylesheet that follows kit.css on a branded page: the
// light tokens restated after kit.css's dark-mode override (so no dark rule
// applies; a dark brand restates the dark tokens instead), the brand colours and font on top, and the header/footer styles.
func brandCSS(b *artifactbrand.Brand) string {
	names, vals := brandTokens(b)
	override := func(name, val string) {
		if val != "" {
			vals[name] = val
		}
	}
	override("--accent", b.Colors.Accent)
	override("--info", b.Colors.Accent)
	for i, c := range b.Colors.Chart {
		override(fmt.Sprintf("--c%d", i+1), c)
	}

	// the text on an accent fill (the poster band): white or near-black, whichever reads better on the brand accent
	vals["--on-accent"] = onAccent(vals["--accent"])
	// theme.style: labels and titles on a branded page use the brand's typeface, never the style's
	vals["--font-label"] = "var(--font)"

	var css strings.Builder
	f := b.Font
	if f.Family != "" {
		for _, face := range []struct {
			file   *artifactbrand.File
			weight int
		}{{f.Regular, 400}, {f.Bold, 700}} {
			if face.file != nil {
				fmt.Fprintf(&css, "@font-face{font-family:%q;font-weight:%d;font-style:normal;font-display:swap;src:url(%s) format(\"woff2\")}\n",
					f.Family, face.weight, face.file.DataURI())
			}
		}
		vals["--font"] = fmt.Sprintf("%q,%s", f.Family, vals["--font"])
	}
	switch f.Stack {
	case "serif":
		vals["--font"] = `Georgia,"Times New Roman",Times,serif`
	case "mono":
		vals["--font"] = "var(--mono)"
	}

	css.WriteString(":root{")
	for _, n := range names {
		if layoutToken(n) {
			continue // type, measure and spacing tokens stay kit.css's, so its media queries still win
		}
		css.WriteString(n + ":" + vals[n] + ";")
	}
	scheme := "light"
	if isDark(b) {
		scheme = "dark"
	}
	css.WriteString("color-scheme:" + scheme + "}\n")
	css.WriteString("html{color-scheme:" + scheme + "}\n")
	if isDark(b) {
		css.WriteString(darkPrintCSS)
		css.WriteString("@page{background:" + vals["--bg"] + "}\n")
	}
	css.WriteString(brandChromeCSS)
	font := strings.ReplaceAll(vals["--font"], "var(--mono)", vals["--mono"])
	css.WriteString(pagedCSS(b, font, vals["--muted"], vals["--line"]))
	return css.String()
}

// cssString quotes s as a CSS string literal. Backslash, quote and every
// control character are escaped, so no brand text can end the string or the
// rule around it.
func cssString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f || r == '<' || r == '>':
			fmt.Fprintf(&b, "\\%x ", r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// pagedCSS is the print layout of a branded page: a cover page (the first
// page, no footer) and, on every other page, the brand footer on the left and
// "Page N of M" on the right in margin boxes. The font is spelled out because
// margin boxes do not see the :root tokens. The footer text is the brand
// footer, or the firm name when none is set.
func pagedCSS(b *artifactbrand.Brand, font, muted, line string) string {
	box := fmt.Sprintf("font-family:%s;font-size:9pt;color:%s;vertical-align:top;padding-top:10pt", font, muted)
	return fmt.Sprintf(`.brand-cover{display:none}
@media print{
.brand-cover{display:flex;flex-direction:column;justify-content:center;align-items:flex-start;gap:14pt;height:8.6in;break-after:page;break-inside:avoid}
.cover-logo{display:block;width:auto;height:auto;max-width:3.2in;max-height:1.4in}
.cover-firm{font-weight:650;font-size:1.3rem;color:var(--accent)}
.cover-title{font-size:2.4rem;line-height:1.15;font-weight:700;margin:.6in 0 0;color:var(--fg)}
.cover-summary{font-size:1.2rem;color:var(--muted);margin:0;max-width:5.5in}
.cover-for{font-size:1.1rem;margin:.4in 0 0;font-weight:600}
.cover-date{color:var(--muted);margin:0}
.brand-foot{display:none}
.page-head h1,.page-head .lede,.page-head .prepared,.head-compact h1,.head-compact .lede,.head-compact .prepared,.head-masthead h1,.head-masthead .lede,.head-masthead .prepared,.head-band h1,.head-band .lede,.head-band .prepared,.head-memo h1,.head-memo .lede,.head-memo .prepared{display:none}
}
@page{margin:.5in .5in .75in;@bottom-left{content:%s;%s;text-align:left;border-top:.5pt solid %s}@bottom-right{content:"Page " counter(page) " of " counter(pages);%s;text-align:right;border-top:.5pt solid %s}}
@page :first{margin:.5in;@bottom-left{content:none;border:0}@bottom-right{content:none;border:0}}
`, cssString(footerText(b)), box, line, box, line)
}

func footerText(b *artifactbrand.Brand) string {
	if b.Footer != "" {
		return b.Footer
	}
	return b.Firm
}

// formatDate renders an ISO date or RFC 3339 datetime as "Jan 2, 2006" (UTC),
// the way kit.js shows it; anything else is returned as given.
func formatDate(s string) string {
	for _, layout := range []string{"2006-01-02", time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format("Jan 2, 2006")
		}
	}
	return s
}

// brandHeader is the logo and firm name above the page. The logo stays an
// <img> data URI (never inlined SVG); with logo_has_name the name text is left
// out because the logo already shows it, and alt carries it for readers.
func brandHeader(b *artifactbrand.Brand) string {
	var s strings.Builder
	s.WriteString(`<div class="brand-bar">`)
	s.WriteString(logoAndName(b, "brand-logo", "brand-firm"))
	s.WriteString("</div>\n")
	return s.String()
}

func logoAndName(b *artifactbrand.Brand, logoClass, firmClass string) string {
	var s strings.Builder
	if b.Logo != nil {
		alt := ""
		if b.LogoHasName {
			alt = html.EscapeString(b.Firm)
		}
		s.WriteString(`<img class="` + logoClass + `" src="` + b.Logo.DataURI() + `" alt="` + alt + `">`)
	}
	if !(b.Logo != nil && b.LogoHasName) {
		s.WriteString(`<span class="` + firmClass + `">` + html.EscapeString(b.Firm) + "</span>")
	}
	return s.String()
}

// brandCover is the print-only first page: logo, title, summary, "Prepared
// for <client>", date and firm name. It is hidden on screen, where the header
// and kit.js's title block show the same facts. The page footer is switched
// off for the first page by pagedCSS.
func brandCover(b *artifactbrand.Brand, spec map[string]any) string {
	str := func(k string) string { s, _ := spec[k].(string); return s }
	var s strings.Builder
	s.WriteString(`<section class="brand-cover" aria-hidden="true">`)
	s.WriteString(logoAndName(b, "cover-logo", "cover-firm"))
	s.WriteString(`<h1 class="cover-title">` + html.EscapeString(str("title")) + "</h1>")
	if v := str("summary"); v != "" {
		s.WriteString(`<p class="cover-summary">` + html.EscapeString(v) + "</p>")
	}
	if v := str("client"); v != "" {
		s.WriteString(`<p class="cover-for">Prepared for ` + html.EscapeString(v) + "</p>")
	}
	if v := str("date"); v != "" {
		s.WriteString(`<p class="cover-date">` + html.EscapeString(formatDate(v)) + "</p>")
	}
	s.WriteString("</section>\n")
	return s.String()
}

func brandFooter(b *artifactbrand.Brand) string {
	return `<footer class="brand-foot">` + html.EscapeString(footerText(b)) + "</footer>\n"
}

// onAccent picks the text colour for a filled accent: white or #0f1216,
// whichever has the higher contrast against accent (a #rgb or #rrggbb hex).
// Anything else gets white.
func onAccent(accent string) string {
	const dark = "#0f1216"
	a := hexLuminance(accent)
	if a < 0 {
		return "#fff"
	}
	contrast := func(l float64) float64 { return (max(a, l) + 0.05) / (min(a, l) + 0.05) }
	if contrast(hexLuminance(dark)) > contrast(1) {
		return dark
	}
	return "#fff"
}

// hexLuminance is the WCAG relative luminance of a #rgb or #rrggbb colour, or
// -1 when s is neither.
func hexLuminance(s string) float64 {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return -1
	}
	var l float64
	for i, w := range []float64{0.2126, 0.7152, 0.0722} {
		n, err := strconv.ParseUint(s[2*i:2*i+2], 16, 8)
		if err != nil {
			return -1
		}
		c := float64(n) / 255
		if c <= 0.03928 {
			c /= 12.92
		} else {
			c = math.Pow((c+0.055)/1.055, 2.4)
		}
		l += w * c
	}
	return l
}
