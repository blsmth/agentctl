package artifactkit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	// maxSparkPoints caps a render-written KPI spark.
	maxSparkPoints = 30
	// maxCompareKeys caps each new/changed list in _meta.tables.
	maxCompareKeys = 500
)

const specOpen = `<script type="application/json" id="spec">`

// SpecFromPage extracts the embedded spec of a rendered kit page. It errors
// when the page has no spec element or the spec is not a JSON object.
func SpecFromPage(page []byte) ([]byte, error) {
	i := bytes.Index(page, []byte(specOpen))
	if i < 0 {
		return nil, errors.New("not a kit page: no spec element")
	}
	rest := page[i+len(specOpen):]
	j := bytes.Index(rest, []byte("</script>"))
	if j < 0 {
		return nil, errors.New("spec element is not closed")
	}
	body := bytes.TrimSpace(rest[:j])
	var top map[string]any
	if err := json.Unmarshal(body, &top); err != nil || top == nil {
		return nil, errors.New("embedded spec is not a JSON object")
	}
	return body, nil
}

// WantsCompare reports whether the spec asks for "compare": "previous".
func WantsCompare(data []byte) bool {
	var top struct {
		Compare string `json:"compare"`
	}
	return json.Unmarshal(data, &top) == nil && top.Compare == "previous"
}

// Compare amends cur with what changed since prev, the spec of revision
// prevRev. It returns the amended spec, the _meta parts it computed (Compare,
// Sparks, Tables; the caller stamps them with WithMeta) and notes for stderr.
// On any problem with prev it returns cur unchanged with a note.
//
// KPI items match on (block title, item label) and table blocks on title, each
// only when unique on both sides, so renamed, removed and reordered blocks just
// stop matching. It sets `delta` and `trend` and extends `spark` only where the
// author left them unset, and never changes a table row.
func Compare(cur, prev []byte, prevRev int) ([]byte, Meta, []string) {
	skip := func(why string) ([]byte, Meta, []string) {
		return cur, Meta{}, []string{"compare: " + why}
	}
	c, err := decodeSpec(cur)
	if err != nil {
		return skip("current spec unreadable: " + err.Error())
	}
	p, err := decodeSpec(prev)
	if err != nil {
		return skip(fmt.Sprintf("revision %d spec unreadable: %v", prevRev, err))
	}
	var m Meta
	var notes []string
	m.Compare = &MetaCompare{Rev: prevRev, Date: prevDate(p)}

	prevSparks := map[string]bool{}
	if pm, ok := p[MetaKey].(map[string]any); ok {
		if ss, ok := pm["sparks"].([]any); ok {
			for _, s := range ss {
				if k, ok := s.(string); ok {
					prevSparks[k] = true
				}
			}
		}
	}
	m.Sparks, notes = compareKPIs(c, p, prevSparks, notes)
	m.Tables, notes = compareTables(c, p, notes)

	out, err := json.Marshal(c)
	if err != nil {
		return skip("encoding the amended spec: " + err.Error())
	}
	return out, m, notes
}

func decodeSpec(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var top map[string]any
	if err := dec.Decode(&top); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after the JSON object")
	}
	if top == nil {
		return nil, errors.New("not a JSON object")
	}
	return top, nil
}

// prevDate is when the previous revision's data was taken: its top-level date
// when that is a datetime, else _meta.published, else a date-only date.
func prevDate(p map[string]any) string {
	d, _ := p["date"].(string)
	if _, err := time.Parse(time.RFC3339, d); err == nil {
		return d
	}
	if pm, ok := p[MetaKey].(map[string]any); ok {
		if s, _ := pm["published"].(string); s != "" {
			return s
		}
	}
	if _, err := time.Parse(time.DateOnly, d); err == nil {
		return d
	}
	return ""
}

func blocksOf(spec map[string]any) []any {
	b, _ := spec["blocks"].([]any)
	return b
}

func blockOf(b any) map[string]any {
	m, _ := b.(map[string]any)
	return m
}

func titleOf(b map[string]any) string {
	t, _ := b["title"].(string)
	return t
}

func num(v any) (float64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := n.Float64()
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, false
	}
	return f, true
}

func fmtNum(f float64) json.Number {
	// Round away binary noise (0.3-0.1) without losing real precision.
	f = math.Round(f*1e9) / 1e9
	if f == 0 {
		f = 0 // no "-0"
	}
	return json.Number(strconv.FormatFloat(f, 'f', -1, 64))
}

// kpiRef is a KPI item and where it sits.
type kpiRef struct {
	item         map[string]any
	block, index int
}

// kpiItems is what compare treats as KPI tiles in a block: the items of a kpis
// block, or the lone item of a one-stat hero, which is keyed by the block's
// label and a title no author can give. Anything else yields no items.
func kpiItems(blk map[string]any) (items []any, title, heroLabel string) {
	items, _ = blk["items"].([]any)
	switch blk["type"] {
	case "kpis":
		return items, titleOf(blk), ""
	case "hero":
		if blk["variant"] == "stat" && len(items) == 1 {
			l, _ := blk["label"].(string)
			return items, "\x00hero", l
		}
	}
	return nil, "", ""
}

// kpiIndex maps "title\x00label" to its item, or to nil when the pair is not
// unique.
func kpiIndex(spec map[string]any) map[string]*kpiRef {
	idx := map[string]*kpiRef{}
	for bi, b := range blocksOf(spec) {
		blk := blockOf(b)
		if blk == nil {
			continue
		}
		items, title, heroLabel := kpiItems(blk)
		for ii, it := range items {
			item := blockOf(it)
			label, _ := item["label"].(string)
			if label == "" {
				label = heroLabel
			}
			if item == nil || label == "" {
				continue
			}
			k := title + "\x00" + label
			if _, dup := idx[k]; dup {
				idx[k] = nil
				continue
			}
			idx[k] = &kpiRef{item, bi, ii}
		}
	}
	return idx
}

func metricUnits(item map[string]any) (format, currency, unit string) {
	format, _ = item["format"].(string)
	if format == "" {
		format = "number"
	}
	currency, _ = item["currency"].(string)
	if currency == "" {
		currency = "USD"
	}
	unit, _ = item["unit"].(string)
	return
}

func compareKPIs(c, p map[string]any, prevSparks map[string]bool, notes []string) ([]string, []string) {
	cur, prev := kpiIndex(c), kpiIndex(p)
	var sparks []string
	// Walk the current spec in order so the output (and _meta.sparks) is stable.
	for bi, b := range blocksOf(c) {
		blk := blockOf(b)
		if blk == nil {
			continue
		}
		items, title, heroLabel := kpiItems(blk)
		for ii, it := range items {
			item := blockOf(it)
			label, _ := item["label"].(string)
			if label == "" {
				label = heroLabel
			}
			if item == nil || label == "" {
				continue
			}
			k := title + "\x00" + label
			cr, pr := cur[k], prev[k]
			if cr == nil {
				notes = append(notes, fmt.Sprintf("compare: kpi %q is not unique in blocks[%d]; skipped", label, bi))
				continue
			}
			if pr == nil {
				if _, seen := prev[k]; seen {
					notes = append(notes, fmt.Sprintf("compare: kpi %q is not unique in the previous revision; skipped", label))
				}
				continue
			}
			format, currency, unit := metricUnits(item)
			pf, pc, pu := metricUnits(pr.item)
			if format != pf || currency != pc || unit != pu {
				notes = append(notes, fmt.Sprintf("compare: kpi %q in blocks[%d] changed format, currency or unit (%s/%s/%q to %s/%s/%q), skipped automatic delta and spark", label, bi, pf, pc, pu, format, currency, unit))
				continue
			}
			cv, cok := num(item["value"])
			pv, pok := num(pr.item["value"])
			if cok && pok {
				if _, has := item["delta"]; !has {
					d := cv - pv
					item["delta"] = fmtNum(d)
					if _, has := item["trend"]; !has {
						if better, _ := item["better"].(string); better != "" {
							item["trend"] = trendFor(better, d)
						}
					}
				}
			}
			if _, has := item["spark"]; cok && !has {
				var pts []any
				switch ps, _ := pr.item["spark"].([]any); {
				case prevSparks[fmt.Sprintf("%d.%d", pr.block, pr.index)] && len(ps) > 0:
					pts = append(pts, ps...)
				case pok:
					pts = append(pts, fmtNum(pv))
				}
				if len(pts) > 0 {
					pts = append(pts, fmtNum(cv))
					if len(pts) > maxSparkPoints {
						pts = pts[len(pts)-maxSparkPoints:]
					}
					item["spark"] = pts
					sparks = append(sparks, fmt.Sprintf("%d.%d", bi, ii))
				}
			}
		}
	}
	return sparks, notes
}

func trendFor(better string, d float64) string {
	switch {
	case d == 0:
		return "neutral"
	case (better == "higher") == (d > 0):
		return "good"
	}
	return "bad"
}

// tableIndex maps a table block's title to it, or nil when the title is not
// unique. Only tables with a row_key take part.
func tableIndex(spec map[string]any) (map[string]*tableRef, map[string]bool) {
	idx := map[string]*tableRef{}
	dups := map[string]bool{}
	for bi, b := range blocksOf(spec) {
		blk := blockOf(b)
		if blk == nil || blk["type"] != "table" {
			continue
		}
		rk, _ := blk["row_key"].(string)
		if rk == "" {
			continue
		}
		t := titleOf(blk)
		if _, dup := idx[t]; dup {
			dups[t] = true
			continue
		}
		idx[t] = &tableRef{blk, rk, bi}
	}
	return idx, dups
}

type tableRef struct {
	block map[string]any
	key   string
	index int
}

// rowKeys maps each row's key to the row; keys seen twice are dropped, since
// they cannot tell rows apart (they are returned so the other side skips them).
func (t *tableRef) rowKeys() (rows map[string]map[string]any, order []string, dups map[string]bool) {
	rows = map[string]map[string]any{}
	dup := map[string]bool{}
	dups = dup
	list, _ := t.block["rows"].([]any)
	for _, r := range list {
		row := blockOf(r)
		k, ok := keyOf(row[t.key])
		if row == nil || !ok {
			continue
		}
		if _, seen := rows[k]; seen {
			dup[k] = true
			continue
		}
		rows[k] = row
		order = append(order, k)
	}
	kept := order[:0]
	for _, k := range order {
		if dup[k] {
			delete(rows, k)
			continue
		}
		kept = append(kept, k)
	}
	return rows, kept, dups
}

// keyOf is a cell's row key: a string, a number as its decimal string, or a
// link cell's text. Empty and null cells have none.
func keyOf(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, x != ""
	case json.Number:
		return x.String(), true
	case map[string]any:
		s, _ := x["text"].(string)
		return s, s != ""
	}
	return "", false
}

func compareTables(c, p map[string]any, notes []string) (map[string]MetaTable, []string) {
	cur, cdup := tableIndex(c)
	prev, pdup := tableIndex(p)
	var out map[string]MetaTable
	for t, ct := range cur {
		if cdup[t] || pdup[t] {
			notes = append(notes, fmt.Sprintf("compare: table title %q is not unique; skipped", t))
			continue
		}
		pt := prev[t]
		if pt == nil {
			continue
		}
		crows, corder, cdupKeys := ct.rowKeys()
		prows, _, pdupKeys := pt.rowKeys()
		mt := MetaTable{New: []string{}, Changed: []string{}}
		for _, k := range corder {
			if pdupKeys[k] {
				continue
			}
			pr, ok := prows[k]
			switch {
			case !ok:
				mt.New = append(mt.New, k)
			case !rowsEqual(crows[k], pr):
				mt.Changed = append(mt.Changed, k)
			}
		}
		for k := range prows {
			if _, ok := crows[k]; !ok && !cdupKeys[k] {
				mt.Gone++
			}
		}
		mt.New, mt.Changed = capKeys(mt.New), capKeys(mt.Changed)
		if out == nil {
			out = map[string]MetaTable{}
		}
		out[strconv.Itoa(ct.index)] = mt
	}
	return out, notes
}

func capKeys(k []string) []string {
	if len(k) > maxCompareKeys {
		return k[:maxCompareKeys]
	}
	return k
}

// rowsEqual compares two rows cell by cell by JSON equality; an absent cell
// equals null.
func rowsEqual(a, b map[string]any) bool {
	for k, av := range a {
		if !jsonEqual(av, b[k]) {
			return false
		}
	}
	for k, bv := range b {
		if _, ok := a[k]; !ok && bv != nil {
			return false
		}
	}
	return true
}

func jsonEqual(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		xf, xok := num(x)
		yf, yok := num(y)
		return x == y || (xok && yok && xf == yf)
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !jsonEqual(x[i], y[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		y, ok := b.(map[string]any)
		return ok && rowsEqual(x, y)
	case string:
		y, ok := b.(string)
		return ok && strings.Compare(x, y) == 0
	}
	return a == b
}
