// Package artifactkit validates artifact kit specs and builds the one
// self-contained HTML page for them, so agents never edit artifact HTML.
// The contract is plugin/skills/artifacts/kit/SPEC.md; kit.js enforces the
// same rules in the browser.
package artifactkit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Error is one problem in a spec, located by its JSON path.
type Error struct {
	Path string
	Msg  string
}

func (e Error) String() string { return e.Path + ": " + e.Msg }

// Errors is the full list of problems in a spec.
type Errors []Error

func (es Errors) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "invalid artifact spec (%d error", len(es))
	if len(es) != 1 {
		b.WriteByte('s')
	}
	b.WriteString("):")
	for _, e := range es {
		b.WriteString("\n  " + e.String())
	}
	return b.String()
}

// Validate checks a JSON spec and returns every problem found, or nil.
func Validate(data []byte) Errors {
	_, errs := parse(data)
	return errs
}

func parse(data []byte) (map[string]any, Errors) {
	dec := json.NewDecoder(bytes.NewReader(data))
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, Errors{{"spec", "not valid JSON: " + err.Error()}}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, Errors{{"spec", "unexpected data after the JSON object"}}
	}
	spec, ok := v.(map[string]any)
	if !ok {
		return nil, Errors{{"spec", "must be a JSON object"}}
	}
	var errs Errors
	checkObj(spec, topSchema, "", &errs)
	checkShape(spec, &errs)
	blocks, _ := spec["blocks"].([]any)
	hasSources := false
	for i, b := range blocks {
		p := "blocks[" + strconv.Itoa(i) + "]"
		if m, ok := b.(map[string]any); ok && m["type"] == "sources" {
			hasSources = true
		}
		validateBlock(b, p, &errs)
	}
	checkTabRuns(blocks, &errs)
	seenDecisions := false
	for i, b := range blocks {
		if m, ok := b.(map[string]any); ok && m["type"] == "decisions" {
			if seenDecisions {
				errs = append(errs, Error{"blocks[" + strconv.Itoa(i) + "].type", "only one decisions block per spec"})
			}
			seenDecisions = true
		}
	}
	if sa, _ := spec["stale_after"].(string); staleRE.MatchString(sa) {
		if d, _ := spec["date"].(string); !isDateTime(d) {
			errs = append(errs, Error{"stale_after", "needs a top-level date that is a datetime: staleness is measured from it (date-only has no time of day)"})
		}
	}
	if !has(spec, "date") {
		checkRelativeNeedsDate(blocks, &errs)
	}
	// a briefing or a board must cite sources
	if shape := ResolveShape(spec); shape == "briefing" || shape == "board" {
		name, _ := spec["shape"].(string)
		if !isShape(name) {
			name, _ = spec["kind"].(string)
		}
		if _, isArr := spec["blocks"].([]any); isArr && !hasSources {
			errs = append(errs, Error{"blocks", "a " + name + " needs a sources block (every number must trace to a source)"})
		}
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return spec, nil
}

func validateBlock(b any, path string, errs *Errors) {
	m, ok := b.(map[string]any)
	if !ok {
		*errs = append(*errs, Error{path, "block must be an object"})
		return
	}
	typ, _ := m["type"].(string)
	schema, known := blockSchemas[typ]
	if !known {
		*errs = append(*errs, Error{path + ".type", fmt.Sprintf("unknown block type %s (expected one of %s)", quote(m["type"]), strings.Join(blockOrder, ", "))})
		return
	}
	var local Errors
	for _, k := range sortedKeys(m) {
		if k != "type" && !hasField(schema, k) {
			msg := unknownField(schema)
			if typ == "section" && slices.Contains(sectionNoFields, k) {
				msg = "a section is a heading, not a box: it takes no " + k
			}
			local = append(local, Error{k, msg})
		}
	}
	for _, f := range schema {
		checkField(m[f.name], has(m, f.name), f, f.name, &local)
	}
	if m["collapsed"] == true && hasField(schema, "collapsed") {
		if title, _ := m["title"].(string); strings.TrimSpace(title) == "" {
			local = append(local, Error{"collapsed", "needs a title: the title is the line left showing when the block is closed"})
		}
	}
	checkCommon(m, &local)
	if len(local) == 0 {
		postBlock(typ, m, &local)
	}
	for _, e := range local {
		*errs = append(*errs, Error{path + "." + e.Path, e.Msg})
	}
}

// unknownField is the message for a key the schema does not have, listing
// the keys it does.
func unknownField(schema []field) string {
	names := make([]string, len(schema))
	for i, f := range schema {
		names[i] = f.name
	}
	return "unknown field (allowed: " + strings.Join(names, ", ") + ")"
}

func has(m map[string]any, k string) bool { _, ok := m[k]; return ok }

func hasField(schema []field, name string) bool {
	return slices.ContainsFunc(schema, func(f field) bool { return f.name == name })
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func quote(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func join(path, k string) string {
	if path == "" {
		return k
	}
	return path + "." + k
}

func checkObj(obj map[string]any, schema []field, path string, errs *Errors) {
	for _, k := range sortedKeys(obj) {
		if !hasField(schema, k) {
			msg := unknownField(schema)
			if k == "exclude" && hasField(schema, "mode") {
				msg += `; exclude was replaced by mode ("only" or "include"); exclude: true is mode: "include"`
			}
			*errs = append(*errs, Error{join(path, k), msg})
		}
	}
	for _, f := range schema {
		checkField(obj[f.name], has(obj, f.name), f, join(path, f.name), errs)
	}
}

var (
	staleRE    = regexp.MustCompile(`^[1-9]\d*(h|d)$`)
	curRE      = regexp.MustCompile(`^[A-Z]{3}$`)
	urlRE      = regexp.MustCompile(`^https?://`)
	dateRE     = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})$`)
	dateTimeRE = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(\.\d+)?(Z|[+-](\d{2}):(\d{2}))$`)
)

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

func validDay(y, m, d int) bool {
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	return t.Year() == y && int(t.Month()) == m && t.Day() == d
}

// isDateOnly reports whether s is a real calendar day as YYYY-MM-DD.
func isDateOnly(s string) bool {
	m := dateRE.FindStringSubmatch(s)
	return m != nil && validDay(atoi(m[1]), atoi(m[2]), atoi(m[3]))
}

// isDateTime reports whether s is an RFC 3339 timestamp (seconds and an
// offset are required).
func isDateTime(s string) bool {
	m := dateTimeRE.FindStringSubmatch(s)
	if m == nil || !validDay(atoi(m[1]), atoi(m[2]), atoi(m[3])) {
		return false
	}
	if atoi(m[4]) >= 24 || atoi(m[5]) >= 60 || atoi(m[6]) >= 60 {
		return false
	}
	return m[9] == "" || (atoi(m[9]) < 24 && atoi(m[10]) < 60)
}

func checkField(val any, present bool, f field, path string, errs *Errors) {
	add := func(msg string) { *errs = append(*errs, Error{path, msg}) }
	if !present {
		if f.req {
			add("required")
		}
		return
	}
	if val == nil {
		switch {
		case f.nul:
		case f.req:
			add("required")
		default:
			add("null is not allowed; omit the field")
		}
		return
	}
	switch f.t {
	case tStr:
		s, ok := val.(string)
		switch {
		case !ok:
			add("expected a string")
		case f.req && strings.TrimSpace(s) == "":
			add("must not be empty")
		case f.max > 0 && utf8.RuneCountInString(s) > f.max:
			add(fmt.Sprintf("must be at most %d characters (got %d)", f.max, utf8.RuneCountInString(s)))
		case f.inline:
			if msg := inlineProblem(s); msg != "" {
				add(msg)
			}
		}
	case tStrNum:
		if _, isS := val.(string); !isS {
			if _, isN := val.(float64); !isN {
				add("expected a string or number")
			}
		}
	case tNum:
		if _, ok := val.(float64); !ok {
			add("expected a number")
		}
	case tBool:
		if _, ok := val.(bool); !ok {
			add("expected true or false")
		}
	case tEnum:
		if s, ok := val.(string); !ok || !slices.Contains(f.enum, s) {
			add(fmt.Sprintf("expected one of %s (got %s)", strings.Join(f.enum, ", "), quote(val)))
		}
	case tISODate:
		if s, ok := val.(string); !ok {
			add("expected a string")
		} else if !isDateOnly(s) && !isDateTime(s) {
			add("expected an ISO date YYYY-MM-DD or an RFC 3339 datetime (got " + quote(s) + ")")
		}
	case tDateTime:
		if s, ok := val.(string); !ok || !isDateTime(s) {
			add("expected an RFC 3339 datetime such as 2026-11-24T09:30:00Z")
		}
	case tPosInt:
		if n, ok := val.(float64); !ok || n < 1 || n != math.Trunc(n) {
			add("expected a positive integer")
		}
	case tStale:
		if s, ok := val.(string); !ok || !staleRE.MatchString(s) {
			add("expected a number of hours or days such as 36h or 7d")
		}
	case tObj:
		o, ok := val.(map[string]any)
		if !ok {
			add("expected an object")
			return
		}
		checkObj(o, f.of, path, errs)
	case tMap:
		o, ok := val.(map[string]any)
		if !ok {
			add("expected an object")
			return
		}
		for _, k := range sortedKeys(o) {
			e, ok := o[k].(map[string]any)
			if !ok {
				*errs = append(*errs, Error{join(path, k), "expected an object"})
				continue
			}
			checkObj(e, f.of, join(path, k), errs)
		}
	case tCur:
		if s, ok := val.(string); !ok || !curRE.MatchString(s) {
			add("expected a 3-letter ISO currency code such as USD")
		}
	case tURL:
		if s, ok := val.(string); !ok || !urlRE.MatchString(s) {
			add("expected an http(s) URL")
		}
	case tImgSrc:
		if s, ok := val.(string); !ok {
			add("expected a string")
		} else if msg := imgSrcProblem(s); msg != "" {
			add(msg)
		}
	case tStrs:
		arr, ok := val.([]any)
		if !ok {
			add("expected an array of strings")
			return
		}
		for j, x := range arr {
			if _, ok := x.(string); !ok {
				*errs = append(*errs, Error{idx(path, j), "expected a string"})
			}
		}
	case tNums:
		arr, ok := val.([]any)
		if !ok {
			add("expected an array of numbers (null for unknown)")
			return
		}
		for j, x := range arr {
			if _, isN := x.(float64); x != nil && !isN {
				*errs = append(*errs, Error{idx(path, j), "expected a number or null"})
			}
		}
	case tRows:
		checkRows(val, path, errs)
	case tCells:
		checkCells(val, path, errs)
	case tArr:
		arr, ok := val.([]any)
		if !ok {
			add("expected an array")
			return
		}
		if f.req && !f.emptyOK && len(arr) == 0 {
			add("must not be empty")
		}
		if f.of != nil {
			for i, el := range arr {
				p := idx(path, i)
				o, ok := el.(map[string]any)
				if !ok {
					*errs = append(*errs, Error{p, "expected an object"})
					continue
				}
				checkObj(o, f.of, p, errs)
			}
		}
	}
}

var schemeRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// dataImgRE matches the data: URIs `render` produces from local files.
var dataImgRE = regexp.MustCompile(`^data:image/(png|jpeg|gif|webp);base64,`)

// imgSrcProblem returns why s is not an acceptable image source, or "". Shape
// only: it never touches the disk. A local path (no scheme) is allowed here and
// inlined by Resolve.
func imgSrcProblem(s string) string {
	switch {
	case strings.TrimSpace(s) == "":
		return "must not be empty"
	case strings.HasPrefix(s, "https://"), dataImgRE.MatchString(s):
		return ""
	case strings.HasPrefix(strings.ToLower(s), "http://"):
		return "http: images are blocked by the page's CSP; use https:// or a local file"
	case schemeRE.MatchString(s):
		return "unsupported scheme in " + quote(s) + " (use a local file path or an https:// URL)"
	}
	return ""
}

func idx(path string, i int) string { return path + "[" + strconv.Itoa(i) + "]" }

func checkRows(val any, path string, errs *Errors) {
	arr, ok := val.([]any)
	if !ok {
		*errs = append(*errs, Error{path, "expected an array of row objects"})
		return
	}
	for j, r := range arr {
		row, ok := r.(map[string]any)
		if !ok {
			*errs = append(*errs, Error{idx(path, j), "expected an object keyed by column key"})
			continue
		}
		for _, k := range sortedKeys(row) {
			p := idx(path, j) + "." + k
			switch x := row[k].(type) {
			case nil, string, float64, bool:
			case map[string]any:
				checkLinkCell(x, p, errs)
			case []any:
				for n, e := range x {
					switch el := e.(type) {
					case string:
					case map[string]any:
						checkBadge(el, idx(p, n), errs)
					default:
						*errs = append(*errs, Error{idx(p, n), "expected a string or a {text, tone} badge"})
					}
				}
			default:
				*errs = append(*errs, Error{p, "expected a string, number, boolean, array of strings, null or a {text, url} link"})
			}
		}
	}
}

// checkBadge checks the shape of a {text, tone?, url?} badges element. Whether the
// column is a badges column is postTable's concern.
func checkBadge(c map[string]any, path string, errs *Errors) {
	for _, k := range sortedKeys(c) {
		if k != "text" && k != "tone" && k != "url" {
			*errs = append(*errs, Error{join(path, k), "unknown field (a badge has only text, tone and url)"})
		}
	}
	if t, ok := c["text"].(string); !ok || strings.TrimSpace(t) == "" {
		*errs = append(*errs, Error{join(path, "text"), "required non-empty string"})
	}
	if v, has := c["tone"]; has {
		if s, _ := v.(string); !slices.Contains(badgeTones, s) {
			*errs = append(*errs, Error{join(path, "tone"), "expected one of " + strings.Join(badgeTones, ", ") + " (got " + quote(v) + ")"})
		}
	}
	if v, has := c["url"]; has {
		if u, ok := v.(string); !ok {
			*errs = append(*errs, Error{join(path, "url"), "expected an http(s) URL"})
		} else if msg := linkURLProblem(u); msg != "" {
			*errs = append(*errs, Error{join(path, "url"), msg})
		}
	}
}

// checkLinkCell checks the shape of a {text, url} table cell. Whether the
// column is a link column is postTable's concern.
func checkLinkCell(c map[string]any, path string, errs *Errors) {
	for _, k := range sortedKeys(c) {
		if k != "text" && k != "url" {
			*errs = append(*errs, Error{join(path, k), "unknown field (a link cell has only text and url)"})
		}
	}
	if t, ok := c["text"].(string); !ok || strings.TrimSpace(t) == "" {
		*errs = append(*errs, Error{join(path, "text"), "required non-empty string"})
	}
	u, ok := c["url"].(string)
	switch {
	case !ok:
		*errs = append(*errs, Error{join(path, "url"), "required http(s) URL"})
	default:
		if msg := linkURLProblem(u); msg != "" {
			*errs = append(*errs, Error{join(path, "url"), msg})
		}
	}
}

// postBlock holds the cross-field rules the per-field schema cannot express.
// It runs only on a block with no per-field errors, so types are trusted.
func postBlock(typ string, b map[string]any, errs *Errors) {
	switch typ {
	case "chart":
		postChart(b, errs)
	case "table":
		postTable(b, errs)
	case "image":
		postImage(b, errs)
	case "progress":
		postProgress(b, errs)
	case "decisions":
		postDecisions(b, errs)
	case "hero":
		postHero(b, errs)
	case "comparison":
		postComparison(b, errs)
	case "timeline":
		postTimeline(b, errs)
	case "quote":
		if s, _ := b["size"].(string); s == "pull" {
			if _, has := b["title"]; has {
				*errs = append(*errs, Error{"title", "not rendered on a pull quote; remove it or use size normal"})
			}
		}
	}
}

// postTimeline allows at most one item in the now state.
func postTimeline(b map[string]any, errs *Errors) {
	items, _ := b["items"].([]any)
	seen := false
	for i, x := range items {
		m, _ := x.(map[string]any)
		if s, _ := m["state"].(string); s != "now" {
			continue
		}
		if seen {
			*errs = append(*errs, Error{idx("items", i) + ".state", "only one timeline item can be now"})
		}
		seen = true
	}
}

// Matrix limits: a comparison with criteria is a grid of at most 4 option
// columns and 8 criterion rows.
const (
	maxMatrixOptions  = 4
	maxMatrixCriteria = 8
)

// matrixTones are the tones a matrix cell may carry.
var matrixTones = []string{"good", "warn", "bad"}

// checkCells checks one criterion's values: each is an inline string, null
// (unknown) or an object {text, lead?, tone?}.
func checkCells(val any, path string, errs *Errors) {
	arr, ok := val.([]any)
	if !ok {
		*errs = append(*errs, Error{path, "expected an array of cells (a string, null or a {text, lead, tone} object)"})
		return
	}
	for j, x := range arr {
		p := idx(path, j)
		switch c := x.(type) {
		case nil:
		case string:
			if msg := inlineProblem(c); msg != "" {
				*errs = append(*errs, Error{p, msg})
			}
		case map[string]any:
			checkObj(c, []field{
				{name: "text", t: tStr, req: true, inline: true},
				{name: "lead", t: tStr, max: 40},
				{name: "tone", t: tEnum, enum: matrixTones},
			}, p, errs)
		default:
			*errs = append(*errs, Error{p, "expected a string, null or a {text, lead, tone} object"})
		}
	}
}

// postComparison checks the options (2 or more, at most one recommended) and,
// with criteria, the matrix rules: 2 to 4 options, no pros or cons, one value
// per option in every criterion.
func postComparison(b map[string]any, errs *Errors) {
	opts, _ := b["options"].([]any)
	if len(opts) < 2 {
		*errs = append(*errs, Error{"options", "needs at least 2 options"})
	}
	rec := 0
	for _, o := range opts {
		if m, ok := o.(map[string]any); ok && m["recommended"] == true {
			rec++
		}
	}
	if rec > 1 {
		*errs = append(*errs, Error{"options", "at most one option may be recommended"})
	}
	crit, has := b["criteria"].([]any)
	if !has {
		return
	}
	if len(crit) < 1 || len(crit) > maxMatrixCriteria {
		*errs = append(*errs, Error{"criteria", fmt.Sprintf("needs 1 to %d criteria (got %d)", maxMatrixCriteria, len(crit))})
	}
	if len(opts) > maxMatrixOptions {
		*errs = append(*errs, Error{"options", fmt.Sprintf("a comparison with criteria takes 2 to %d options (got %d)", maxMatrixOptions, len(opts))})
	}
	for _, o := range opts {
		if m, ok := o.(map[string]any); ok && (m["pros"] != nil || m["cons"] != nil) {
			*errs = append(*errs, Error{"criteria", "use criteria or pros/cons, not both"})
			break
		}
	}
	for i, c := range crit {
		m, _ := c.(map[string]any)
		vals, ok := m["values"].([]any)
		if ok && len(vals) != len(opts) {
			*errs = append(*errs, Error{idx("criteria", i) + ".values", fmt.Sprintf("%d options need %d values, got %d", len(opts), len(opts), len(vals))})
		}
	}
}

// Decision option limits: a button label must fit a phone row.
const (
	maxDecisionOptions   = 4
	maxDecisionOptionLen = 24
)

// postDecisions checks each decision item: options are 2 to 4 short unique
// strings, recommended is one of them, and answer goes with status decided.
func postDecisions(b map[string]any, errs *Errors) {
	items, _ := b["items"].([]any)
	for i, it := range items {
		m, _ := it.(map[string]any)
		p := idx("items", i)
		add := func(k, msg string) { *errs = append(*errs, Error{p + "." + k, msg}) }
		opts, _ := m["options"].([]any)
		if has(m, "options") {
			seen := map[string]bool{}
			if len(opts) < 2 || len(opts) > maxDecisionOptions {
				add("options", fmt.Sprintf("needs 2 to %d options (got %d)", maxDecisionOptions, len(opts)))
			}
			for j, o := range opts {
				s, _ := o.(string)
				switch {
				case strings.TrimSpace(s) == "":
					*errs = append(*errs, Error{idx(p+".options", j), "must not be empty"})
				case utf8.RuneCountInString(s) > maxDecisionOptionLen:
					*errs = append(*errs, Error{idx(p+".options", j), fmt.Sprintf("must be at most %d characters (got %d)", maxDecisionOptionLen, utf8.RuneCountInString(s))})
				case seen[s]:
					*errs = append(*errs, Error{idx(p+".options", j), "duplicate option " + quote(s)})
				}
				seen[s] = true
			}
		}
		if rec, ok := m["recommended"].(string); ok {
			found := false
			for _, o := range opts {
				if o == rec {
					found = true
				}
			}
			if !found {
				add("recommended", "must be one of options")
			}
		}
		decided := m["status"] == "decided"
		ans, hasAns := m["answer"].(string)
		switch {
		case decided && strings.TrimSpace(ans) == "":
			add("answer", "required when status is decided")
		case !decided && has(m, "answer"):
			add("answer", "only a decided item has an answer (set status: decided)")
		case hasAns && strings.TrimSpace(ans) == "":
			add("answer", "must not be empty")
		}
	}
}

func postChart(b map[string]any, errs *Errors) {
	add := func(path, msg string) { *errs = append(*errs, Error{path, msg}) }
	typ, _ := b["chart"].(string)
	labels, hasLabels := b["labels"].([]any)
	series, _ := b["series"].([]any)
	scatter := typ == "scatter"
	switch {
	case scatter && hasLabels:
		add("labels", "a scatter chart does not use labels; give each series an x array")
	case !scatter && !hasLabels:
		add("labels", "required")
	}
	for i, s := range series {
		sm, _ := s.(map[string]any)
		vals, _ := sm["values"].([]any)
		xs, hasX := sm["x"].([]any)
		switch {
		case scatter:
			if !hasX {
				add(fmt.Sprintf("series[%d].x", i), "required for a scatter chart")
				continue
			}
			if len(xs) != len(vals) {
				add(fmt.Sprintf("series[%d].x", i), fmt.Sprintf("has %d values but values has %d", len(xs), len(vals)))
			}
			for j, x := range xs {
				if x == nil {
					add(idx(fmt.Sprintf("series[%d].x", i), j), "expected a number, not null")
				}
			}
		case hasX:
			add(fmt.Sprintf("series[%d].x", i), "only a scatter chart takes x")
		case len(vals) != len(labels):
			add(fmt.Sprintf("series[%d].values", i), fmt.Sprintf("has %d values but labels has %d", len(vals), len(labels)))
		}
	}
	if typ != "bars" {
		for _, k := range []string{"format", "currency"} {
			if _, ok := b[k]; ok {
				add(k, "only a bars chart takes "+k)
			}
		}
	}
	if typ != "bar" && typ != "stacked_bar" && typ != "doughnut" {
		if _, ok := b["values"]; ok {
			add("values", "a "+typ+" chart does not support this field")
		}
	}
	if typ == "bars" {
		postBars(b, series, add)
		return
	}
	if typ == "area" && len(series) > 1 {
		for i, s := range series {
			vals, _ := s.(map[string]any)["values"].([]any)
			for j, v := range vals {
				if v == nil {
					add(idx(fmt.Sprintf("series[%d].values", i), j), "a stacked area cannot contain null (unknown values would misstate the stack)")
				}
			}
		}
	}
	if typ != "doughnut" && typ != "scatter" {
		if b["x_axis"] == "date" {
			for i, l := range labels {
				if s, _ := l.(string); !isDateOnly(s) {
					add(fmt.Sprintf("labels[%d]", i), "x_axis \"date\" needs ISO dates YYYY-MM-DD (got "+quote(l)+")")
				}
			}
		}
		return
	}
	for _, k := range []string{"horizontal", "x_axis"} {
		if _, ok := b[k]; ok {
			add(k, "a "+typ+" chart does not support this field")
		}
	}
	if typ == "scatter" {
		return
	}
	if len(series) != 1 {
		add("series", "a doughnut needs exactly one series")
		return
	}
	vals, _ := series[0].(map[string]any)["values"].([]any)
	if slices.Contains(vals, nil) {
		add("series[0].values", "a doughnut cannot contain null")
	}
}

// postBars checks the ranked-bars chart: one series, no negatives, none of the axis fields.
func postBars(b map[string]any, series []any, add func(path, msg string)) {
	for _, k := range []string{"horizontal", "x_axis", "x_label", "y_label"} {
		if _, ok := b[k]; ok {
			add(k, "a bars chart does not support this field")
		}
	}
	if len(series) != 1 {
		add("series", "a bars chart needs exactly one series")
		return
	}
	vals, _ := series[0].(map[string]any)["values"].([]any)
	for j, v := range vals {
		if n, ok := v.(float64); ok && n < 0 {
			add(idx("series[0].values", j), "a bars chart cannot show a negative value")
		}
	}
}

// totalTypes are the column types a totals row can sum.
var totalTypes = []string{"number", "currency", "duration"}

func postProgress(b map[string]any, errs *Errors) {
	items, _ := b["items"].([]any)
	for i, it := range items {
		m, _ := it.(map[string]any)
		p := fmt.Sprintf("items[%d].", i)
		if mx, ok := m["max"].(float64); ok && mx <= 0 {
			*errs = append(*errs, Error{p + "max", "must be greater than 0"})
		}
		if _, ok := m["max"]; !ok {
			for _, k := range []string{"format", "currency"} {
				if _, has := m[k]; has {
					*errs = append(*errs, Error{p + k, "needs max: without it value is a percent"})
				}
			}
		}
	}
}

func postTable(b map[string]any, errs *Errors) {
	if rk, ok := b["row_key"].(string); ok {
		found := false
		cols, _ := b["columns"].([]any)
		for _, c := range cols {
			if cm, _ := c.(map[string]any); cm["key"] == rk {
				found = true
			}
		}
		if !found {
			*errs = append(*errs, Error{"row_key", "no column with this key"})
		}
	}
	cols, _ := b["columns"].([]any)
	rows, _ := b["rows"].([]any)
	types := map[string]string{}
	hidden := map[string]bool{}
	firstVisible, hasPrimary := true, false
	for i, c := range cols {
		cm, _ := c.(map[string]any)
		key, _ := cm["key"].(string)
		if cm["primary"] == true {
			switch {
			case cm["hidden"] == true:
				*errs = append(*errs, Error{fmt.Sprintf("columns[%d].primary", i), "primary cannot be on a hidden column"})
			case firstVisible:
				*errs = append(*errs, Error{fmt.Sprintf("columns[%d].primary", i), "primary cannot be on the first visible column (it is the card title)"})
			case hasPrimary:
				*errs = append(*errs, Error{fmt.Sprintf("columns[%d].primary", i), "at most one column can be primary"})
			}
			hasPrimary = true
		}
		if cm["hidden"] != true {
			firstVisible = false
		}
		if _, dup := types[key]; dup {
			*errs = append(*errs, Error{fmt.Sprintf("columns[%d].key", i), "duplicate column key " + quote(key)})
		}
		types[key], _ = cm["type"].(string)
		hidden[key] = cm["hidden"] == true
		if cm["relative"] == true && types[key] != "date" && types[key] != "datetime" {
			*errs = append(*errs, Error{fmt.Sprintf("columns[%d].relative", i), "relative needs a date or datetime column (column " + quote(key) + " is " + typeName(types[key]) + ")"})
		}
		if n, has := cm["tone_after"].(float64); has {
			switch {
			case types[key] != "date" && types[key] != "datetime":
				*errs = append(*errs, Error{fmt.Sprintf("columns[%d].tone_after", i), "tone_after needs a date or datetime column (column " + quote(key) + " is " + typeName(types[key]) + ")"})
			case n < 0:
				*errs = append(*errs, Error{fmt.Sprintf("columns[%d].tone_after", i), "must not be negative"})
			}
		}
	}
	for i, r := range rows {
		row, _ := r.(map[string]any)
		for _, k := range sortedKeys(row) {
			p := fmt.Sprintf("rows[%d].%s", i, k)
			typ, ok := types[k]
			if !ok {
				*errs = append(*errs, Error{p, "no column with this key"})
				continue
			}
			s, isStr := row[k].(string)
			_, isObj := row[k].(map[string]any)
			arr, isArr := row[k].([]any)
			_, isBool := row[k].(bool)
			listy := typ == "badges" || typ == "tags"
			switch {
			case typ == "link" && row[k] != nil && !isObj:
				*errs = append(*errs, Error{p, "a link column needs {\"text\": ..., \"url\": ...} or null"})
			case typ != "link" && isObj:
				*errs = append(*errs, Error{p, "a {text, url} cell needs a column of type link"})
			case typ == "tags" && slices.ContainsFunc(arr, func(e any) bool { _, o := e.(map[string]any); return o }):
				*errs = append(*errs, Error{p, "a {text, tone, url} badge needs a column of type badges"})
			case isArr && !listy:
				*errs = append(*errs, Error{p, "an array needs a badges or tags column"})
			case listy && row[k] != nil && !isArr:
				*errs = append(*errs, Error{p, "a " + typ + " cell is an array of strings or null"})
			case typ == "boolean" && row[k] != nil && !isBool:
				*errs = append(*errs, Error{p, "a boolean cell is true, false or null"})
			case row[k] == nil || (typ != "date" && typ != "datetime"):
			case typ == "date" && !(isStr && (isDateOnly(s) || isDateTime(s))):
				*errs = append(*errs, Error{p, "expected an ISO date YYYY-MM-DD or an RFC 3339 datetime"})
			case typ == "datetime" && !(isStr && isDateTime(s)):
				*errs = append(*errs, Error{p, "expected an RFC 3339 datetime such as 2026-11-24T09:30:00Z"})
			}
		}
	}
	postTableControls(b, types, hidden, errs)
	totals, _ := b["totals"].([]any)
	for i, t := range totals {
		key, _ := t.(string)
		typ, ok := types[key]
		switch {
		case !ok:
			*errs = append(*errs, Error{fmt.Sprintf("totals[%d]", i), "no column with this key"})
		case hidden[key]:
			*errs = append(*errs, Error{fmt.Sprintf("totals[%d]", i), "a hidden column cannot be totalled"})
		case !slices.Contains(totalTypes, typ):
			*errs = append(*errs, Error{fmt.Sprintf("totals[%d]", i), "only number, currency and duration columns can be totalled (column " + quote(key) + " is " + typeName(typ) + ")"})
		}
	}
	if _, ok := b["totals_label"]; ok && len(totals) == 0 {
		*errs = append(*errs, Error{"totals_label", "needs totals"})
	}
	untotalled := false
	for k := range types {
		if !hidden[k] && !slices.Contains(totals, any(k)) {
			untotalled = true
		}
	}
	if len(totals) > 0 && !untotalled {
		*errs = append(*errs, Error{"totals", "leave at least one column untotalled to carry the label"})
	}
	if sb, ok := b["sort_by"].(string); ok {
		if _, found := types[sb]; !found {
			*errs = append(*errs, Error{"sort_by", "no column with this key"})
		}
	}
}

func typeName(t string) string {
	if t == "" {
		return "text"
	}
	return t
}

func postImage(b map[string]any, errs *Errors) {
	_, hasSrc := b["src"]
	imgs, hasImgs := b["images"].([]any)
	switch {
	case hasSrc && hasImgs:
		*errs = append(*errs, Error{"images", "give either src or images, not both"})
	case !hasSrc && !hasImgs:
		*errs = append(*errs, Error{"src", "required (or give images for a gallery)"})
	case hasImgs && len(imgs) == 0:
		*errs = append(*errs, Error{"images", "must not be empty"})
	case hasSrc:
		if alt, _ := b["alt"].(string); strings.TrimSpace(alt) == "" {
			*errs = append(*errs, Error{"alt", "required with src"})
		}
	}
	if _, ok := b["alt"]; ok && hasImgs {
		*errs = append(*errs, Error{"alt", "not allowed with images; set alt on each image"})
	}
}

// postTableControls checks the interactive-table fields against the columns:
// something must stay visible, filters/toggles/row_tone must point at real
// columns of the right type, and row_tone cells must be tones.
func postTableControls(b map[string]any, types map[string]string, hidden map[string]bool, errs *Errors) {
	add := func(path, msg string) { *errs = append(*errs, Error{path, msg}) }
	allHidden := len(types) > 0
	for k := range types {
		if !hidden[k] {
			allHidden = false
		}
	}
	if allHidden {
		add("columns", "at least one column must be visible (not hidden)")
	}
	filters, _ := b["filters"].([]any)
	for i, f := range filters {
		key, _ := f.(string)
		if _, ok := types[key]; !ok {
			add(fmt.Sprintf("filters[%d]", i), "no column with this key")
		}
	}
	toggles, _ := b["toggles"].([]any)
	for i, t := range toggles {
		tm, _ := t.(map[string]any)
		key, _ := tm["column"].(string)
		p := fmt.Sprintf("toggles[%d].column", i)
		switch typ, ok := types[key]; {
		case !ok:
			add(p, "no column with this key")
		case typ != "boolean":
			add(p, "a toggle needs a boolean column (column "+quote(key)+" is "+typeName(typ)+")")
		}
	}
	tone, ok := b["row_tone"].(string)
	if !ok {
		return
	}
	if _, found := types[tone]; !found {
		add("row_tone", "no column with this key")
		return
	}
	rows, _ := b["rows"].([]any)
	for i, r := range rows {
		row, _ := r.(map[string]any)
		if v := row[tone]; v != nil {
			if s, _ := v.(string); !slices.Contains(tones, s) {
				add(fmt.Sprintf("rows[%d].%s", i, tone), "row_tone values are good, warn, bad, info or null (got "+quote(v)+")")
			}
		}
	}
}

// checkRelativeNeedsDate flags every relative or tone_after column when the spec has no
// date: relative ages are measured from it, so the page stays deterministic.
func checkRelativeNeedsDate(blocks []any, errs *Errors) {
	for i, b := range blocks {
		m, _ := b.(map[string]any)
		cols, _ := m["columns"].([]any)
		for j, c := range cols {
			cm, _ := c.(map[string]any)
			if cm["relative"] == true {
				*errs = append(*errs, Error{fmt.Sprintf("blocks[%d].columns[%d].relative", i, j), "relative needs a top-level date: ages are measured from the spec's date, not the viewer's clock"})
			}
			if _, has := cm["tone_after"]; has {
				*errs = append(*errs, Error{fmt.Sprintf("blocks[%d].columns[%d].tone_after", i, j), "tone_after needs a top-level date: ages are measured from the spec's date, not the viewer's clock"})
			}
		}
	}
}

// checkCommon holds the rules for the fields every block shares: count needs a
// title to sit beside, and a tabbed block cannot also be collapsed or half
// width (the tab panel owns its heading and its full width).
func checkCommon(m map[string]any, errs *Errors) {
	if typ, _ := m["type"].(string); m["emphasis"] == "strong" && !slices.Contains([]string{"hero", "decisions", "section", "sources"}, typ) {
		if title, _ := m["title"].(string); strings.TrimSpace(title) == "" {
			*errs = append(*errs, Error{"emphasis", "emphasis: strong needs a title"})
		}
	}
	if m["count"] == true {
		if title, _ := m["title"].(string); strings.TrimSpace(title) == "" {
			*errs = append(*errs, Error{"count", "needs a title: the count is shown after it"})
		}
	}
	if m["break_before"] == true {
		switch {
		case has(m, "tab"):
			*errs = append(*errs, Error{"break_before", "a tabbed block cannot also be break_before: a tab panel is not a page"})
		case isRowSpan(m["span"]):
			*errs = append(*errs, Error{"break_before", fmt.Sprintf("a span: %s block cannot also be break_before: it shares its row with a neighbour", m["span"])})
		}
	}
	tab, ok := m["tab"].(string)
	if !ok {
		return
	}
	switch {
	case strings.TrimSpace(tab) == "":
		*errs = append(*errs, Error{"tab", "must not be empty"})
	case m["collapsed"] == true:
		*errs = append(*errs, Error{"tab", "a tabbed block cannot also be collapsed"})
	case isRowSpan(m["span"]):
		*errs = append(*errs, Error{"tab", fmt.Sprintf("a tabbed block cannot also be span: %s", m["span"])})
	}
}

// sectionNoFields are the layout fields a section rejects with a pointed message.
var sectionNoFields = []string{"span", "collapsed", "tab", "count", "emphasis"}

// isRowSpan reports whether a span value shares a row with its neighbours.
func isRowSpan(v any) bool {
	s, _ := v.(string)
	return s == "half" || s == "third" || s == "two_thirds"
}

// checkTabRuns flags every run of consecutive tabbed blocks that has fewer
// than two distinct labels: one tab is just a block with a heading.
func checkTabRuns(blocks []any, errs *Errors) {
	start, labels := -1, map[string]bool{}
	flush := func() {
		if start >= 0 && len(labels) < 2 {
			*errs = append(*errs, Error{fmt.Sprintf("blocks[%d].tab", start), "a run of tabbed blocks needs at least 2 distinct tab labels (give the neighbouring blocks another tab, or drop tab)"})
		}
		start, labels = -1, map[string]bool{}
	}
	for i, b := range blocks {
		m, _ := b.(map[string]any)
		tab, ok := m["tab"].(string)
		if !ok || strings.TrimSpace(tab) == "" {
			flush()
			continue
		}
		if start < 0 {
			start = i
		}
		labels[tab] = true
	}
	flush()
}

// heroFields are the fields each hero variant takes besides variant, span and break_before.
var heroFields = map[string][]string{
	"stat":      {"label", "items", "note", "size"},
	"statement": {"label", "text"},
	"figure":    {"src", "alt", "caption"},
}

const maxHeroItems = 3

// postHero checks a hero against its variant: a field that belongs to another
// variant is an error at that field, each variant has what it needs, a stat has
// one to three items, labelled when there are several, and only a lone stat
// carries a trend line.
func postHero(b map[string]any, errs *Errors) {
	variant, _ := b["variant"].(string)
	own := heroFields[variant]
	for _, k := range sortedKeys(b) {
		if k == "type" || k == "variant" || k == "span" || k == "break_before" || slices.Contains(own, k) {
			continue
		}
		*errs = append(*errs, Error{k, "not allowed on a " + variant + " hero (it takes " + strings.Join(own, ", ") + ")"})
	}
	if len(*errs) > 0 {
		return
	}
	need := func(k string) {
		if s, _ := b[k].(string); strings.TrimSpace(s) == "" {
			*errs = append(*errs, Error{k, "required on a " + variant + " hero"})
		}
	}
	switch variant {
	case "statement":
		need("text")
	case "figure":
		need("src")
		need("alt")
	case "stat":
		items, ok := b["items"].([]any)
		if !ok || len(items) == 0 || len(items) > maxHeroItems {
			*errs = append(*errs, Error{"items", fmt.Sprintf("a stat hero needs 1 to %d items (got %d)", maxHeroItems, len(items))})
			return
		}
		for i, it := range items {
			m, _ := it.(map[string]any)
			p := idx("items", i)
			if len(items) > 1 {
				if l, _ := m["label"].(string); strings.TrimSpace(l) == "" {
					*errs = append(*errs, Error{p + ".label", "required when a hero has more than one item"})
				}
			}
			if len(items) > 1 && has(m, "spark") {
				*errs = append(*errs, Error{p + ".spark", "a trend line goes with a single stat; drop spark or use one item"})
			}
		}
	}
}
