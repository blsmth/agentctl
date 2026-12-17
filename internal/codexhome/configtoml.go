package codexhome

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// TOMLString returns s as a TOML basic string ("..."), escaped so it always
// parses back to s: a raw value could otherwise read as some other TOML type
// (a number, a table, a broken string).
func TOMLString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// bareKey reports whether k can be written as a bare TOML key.
func bareKey(k string) bool {
	if k == "" {
		return false
	}
	for _, r := range k {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// tablePath is a TOML table's key path, e.g. {"projects", "/repo"}.
type tablePath []string

// headers returns the header lines that open p, in the forms agentctl
// recognises: each key bare when it can be, else as a basic or a literal
// string.
func (p tablePath) headers() []string {
	forms := [][]string{{}}
	for _, k := range p {
		var opts []string
		if bareKey(k) {
			opts = append(opts, k)
		}
		opts = append(opts, TOMLString(k))
		if !strings.ContainsAny(k, "'\n\r") {
			opts = append(opts, "'"+k+"'")
		}
		var next [][]string
		for _, f := range forms {
			for _, o := range opts {
				next = append(next, append(append([]string(nil), f...), o))
			}
		}
		forms = next
	}
	out := make([]string, 0, len(forms))
	for _, f := range forms {
		out = append(out, "["+strings.Join(f, ".")+"]")
	}
	return out
}

// header is the form agentctl writes.
func (p tablePath) header() string {
	parts := make([]string, len(p))
	for i, k := range p {
		if bareKey(k) {
			parts[i] = k
		} else {
			parts[i] = TOMLString(k)
		}
	}
	return "[" + strings.Join(parts, ".") + "]"
}

// lookup returns the value at p.key in a decoded document.
func lookup(doc map[string]any, p tablePath, key string) (table map[string]any, value any, tableOK bool) {
	cur := doc
	for _, k := range p {
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil, nil, false
		}
		cur = next
	}
	return cur, cur[key], true
}

func decodeTOML(data []byte) (map[string]any, error) {
	doc := map[string]any{}
	if _, err := toml.Decode(string(data), &doc); err != nil {
		return nil, err
	}
	return doc, nil
}

// setValue makes p.key = value (value already TOML-encoded) in the TOML
// text data and returns the new text and whether it changed. want is the
// decoded value to expect. An existing different value is replaced only
// when overwrite is set. The edit is textual: a missing table is appended,
// a missing key inserted under the table's header, a wrong value's line
// replaced. Everything else (comments, layout) is untouched. The result is
// decoded again and refused unless it parses and holds want.
func setValue(data []byte, p tablePath, key, value string, want any, overwrite bool) ([]byte, bool, error) {
	doc, err := decodeTOML(data)
	if err != nil {
		return nil, false, fmt.Errorf("parsing %s: %w", ConfigFile, err)
	}
	_, cur, tableOK := lookup(doc, p, key)
	if tableOK && cur == want {
		return data, false, nil
	}
	if tableOK && cur != nil && !overwrite {
		return data, false, nil
	}

	var out []byte
	if !tableOK {
		// An appended [a.b."c"] header is only valid when a and a.b are
		// ordinary tables. The decoder accepts extending an inline table
		// (a = { b = {} }) but Codex's stricter parser would then reject
		// the whole file, so an ancestor that exists without any header
		// line naming it is refused.
		for i := 1; i < len(p); i++ {
			anc := p[:i]
			if existsTable(doc, anc) && !hasHeaderUnder(data, anc) {
				return nil, false, fmt.Errorf("%s defines %s inline or with dotted keys, which agentctl does not edit; add %s.%s = %s there by hand",
					ConfigFile, strings.Trim(anc.header(), "[]"), strings.Trim(p.header(), "[]"), key, value)
			}
		}
		out = append([]byte(nil), data...)
		if len(out) > 0 && out[len(out)-1] != '\n' {
			out = append(out, '\n')
		}
		if len(out) > 0 {
			out = append(out, '\n')
		}
		out = append(out, p.header()+"\n"+key+" = "+value+"\n"...)
	} else {
		out, err = editInTable(data, p, key, key+" = "+value)
		if err != nil {
			return nil, false, err
		}
	}

	check, err := decodeTOML(out)
	if err != nil {
		return nil, false, fmt.Errorf("editing %s produced invalid TOML (left unchanged): %w", ConfigFile, err)
	}
	if _, got, _ := lookup(check, p, key); got != want {
		return nil, false, fmt.Errorf("editing %s: %s %s did not take (left unchanged); set it by hand", ConfigFile, p.header(), key)
	}
	return out, true, nil
}

// existsTable reports whether p names a table in doc.
func existsTable(doc map[string]any, p tablePath) bool {
	_, _, ok := lookup(doc, p, "")
	return ok
}

// hasHeaderUnder reports whether data has a table header for p or one of
// its sub-tables ([p] or [p.x...]), which shows p is an ordinary table.
func hasHeaderUnder(data []byte, p tablePath) bool {
	var prefixes []string
	for _, h := range p.headers() {
		h = strings.TrimSuffix(h, "]")
		prefixes = append(prefixes, h+"]", h+".", "["+h+"]", "["+h+".")
	}
	for l := range strings.SplitSeq(string(data), "\n") {
		t := strings.TrimSpace(l)
		if !strings.HasPrefix(t, "[") {
			continue
		}
		for _, pre := range prefixes {
			if strings.HasPrefix(t, pre) {
				return true
			}
		}
	}
	return false
}

// editInTable replaces key's line in the table p opens, or inserts line
// right after the header when the key is absent.
func editInTable(data []byte, p tablePath, key, line string) ([]byte, error) {
	lines := strings.SplitAfter(string(data), "\n")
	headers := p.headers()
	start := -1
	for i, l := range lines {
		t := strings.TrimSpace(stripComment(l))
		if slices.Contains(headers, t) {
			start = i
		}
		if start >= 0 {
			break
		}
	}
	if start < 0 {
		return nil, fmt.Errorf("%s defines %s in a form agentctl does not edit; set %s there by hand", ConfigFile, p.header(), key)
	}
	nl := "\n"
	for i := start + 1; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if strings.HasPrefix(t, "[") {
			break
		}
		k, _, ok := strings.Cut(t, "=")
		if !ok {
			continue
		}
		if strings.TrimSpace(k) == key || strings.TrimSpace(k) == TOMLString(key) {
			if !strings.HasSuffix(lines[i], "\n") {
				nl = ""
			}
			lines[i] = line + nl
			return []byte(strings.Join(lines, "")), nil
		}
	}
	if !strings.HasSuffix(lines[start], "\n") {
		lines[start] += "\n"
	}
	lines = append(lines[:start+1], append([]string{line + "\n"}, lines[start+1:]...)...)
	return []byte(strings.Join(lines, "")), nil
}

// stripComment drops a trailing # comment from a header line. Header keys
// agentctl looks for never contain '#' outside quotes in practice; a quoted
// '#' just makes the header not match, which is reported, not mis-edited.
func stripComment(l string) string {
	if i := strings.LastIndex(l, "]"); i >= 0 {
		if j := strings.Index(l[i:], "#"); j >= 0 {
			return l[:i+j]
		}
	}
	return l
}

// trustedHashes returns every hooks.state.<key>.trusted_hash in data.
func trustedHashes(data []byte) (map[string]string, error) {
	out := map[string]string{}
	if len(bytes.TrimSpace(data)) == 0 {
		return out, nil
	}
	doc, err := decodeTOML(data)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", ConfigFile, err)
	}
	state, _, ok := lookup(doc, tablePath{"hooks"}, "state")
	if !ok {
		return out, nil
	}
	entries, _ := state["state"].(map[string]any)
	for k, v := range entries {
		if t, ok := v.(map[string]any); ok {
			if h, ok := t["trusted_hash"].(string); ok {
				out[k] = h
			}
		}
	}
	return out, nil
}

// hookDisabled reports whether hooks.state.<key>.enabled is false in data.
func hookDisabled(data []byte, key string) bool {
	doc, err := decodeTOML(data)
	if err != nil {
		return false
	}
	_, v, _ := lookup(doc, tablePath{"hooks", "state", key}, "enabled")
	return v == false
}
