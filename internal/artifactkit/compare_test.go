package artifactkit

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

func readCompare(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/compare/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func decode(t *testing.T, b []byte) map[string]any {
	t.Helper()
	m, err := decodeSpec(b)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func kpi(t *testing.T, spec map[string]any, block, item int) map[string]any {
	t.Helper()
	return blockOf(blockOf(blocksOf(spec)[block])["items"].([]any)[item])
}

func TestCompareMetricUnits(t *testing.T) {
	for _, tc := range []struct {
		name, prev, cur string
		skip            bool
	}{
		{"number default", "", `,"format":"number"`, false},
		{"USD default", `,"format":"currency","currency":"USD"`, `,"format":"currency"`, false},
		{"percent", `,"format":"percent"`, `,"format":"percent"`, false},
		{"format", "", `,"format":"percent"`, true},
		{"currency", `,"format":"currency"`, `,"format":"currency","currency":"EUR"`, true},
		{"unit", `,"unit":"ms"`, `,"unit":"s"`, true},
		{"unit removed", `,"unit":"ms"`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := func(fields string) []byte {
				return []byte(`{"blocks":[{"type":"hero","variant":"stat","label":"Rate","items":[{` + fields + `}]}],"_meta":{"sparks":["0.0"]}}`)
			}
			prev := spec(`"value":0.9,"spark":[1,0.9]` + tc.prev)
			cur := `"value":0.4,"better":"lower"` + tc.cur
			out, meta, notes := Compare(spec(cur), prev, 1)
			it := kpi(t, decode(t, out), 0, 0)
			if tc.skip {
				if len(notes) != 1 || !strings.Contains(notes[0], "Rate") || len(meta.Sparks) != 0 || it["delta"] != nil || it["trend"] != nil || it["spark"] != nil {
					t.Fatalf("unexpected comparison: %v %v %v", it, meta, notes)
				}
				own := spec(cur + `,"delta":"keep","trend":"bad","spark":[2]`)
				out, _, _ = Compare(own, prev, 1)
				if !reflect.DeepEqual(decode(t, out), decode(t, own)) {
					t.Errorf("changed authored values: %s", out)
				}
			} else if len(notes) != 0 || it["delta"] != json.Number("-0.5") || it["trend"] != "good" || len(meta.Sparks) != 1 {
				t.Errorf("missing comparison: %v %v %v", it, meta, notes)
			}
		})
	}
}

func TestCompareSnapshots(t *testing.T) {
	out, meta, notes := Compare(readCompare(t, "cur.json"), readCompare(t, "prev.json"), 3)
	if len(notes) != 0 {
		t.Errorf("notes = %v", notes)
	}
	got := decode(t, out)
	// The kpis block moved to index 1: matching is by title and label.
	if d := kpi(t, got, 1, 0)["delta"]; d != json.Number("2") {
		t.Errorf("Open delta = %v", d)
	}
	cost := kpi(t, got, 1, 1)
	if cost["delta"] != json.Number("-0.5") || cost["trend"] != "good" {
		t.Errorf("Cost = %v", cost)
	}
	for i, name := range map[int]string{2: "renamed", 3: "non-numeric"} {
		it := kpi(t, got, 1, i)
		if _, ok := it["delta"]; ok {
			t.Errorf("%s KPI got a delta: %v", name, it)
		}
		if _, ok := it["spark"]; ok && i == 3 {
			t.Errorf("%s KPI got a spark: %v", name, it)
		}
	}
	own := kpi(t, got, 1, 4)
	if own["delta"] != "keep" || !reflect.DeepEqual(own["spark"], []any{json.Number("9")}) {
		t.Errorf("author fields touched: %v", own)
	}
	if meta.Compare == nil || meta.Compare.Rev != 3 || meta.Compare.Date != "2026-12-08T12:32:00Z" {
		t.Errorf("compare = %+v", meta.Compare)
	}
	wantTable := MetaTable{New: []string{"#4"}, Changed: []string{"#2"}, Gone: 1}
	if !reflect.DeepEqual(meta.Tables["0"], wantTable) {
		t.Errorf("tables = %+v, want %+v", meta.Tables, wantTable)
	}
	// Rows are never touched.
	if rows := blockOf(blocksOf(got)[0])["rows"].([]any); len(rows) != 4 {
		t.Errorf("rows = %d", len(rows))
	}
}

func TestCompareTrend(t *testing.T) {
	for _, tt := range []struct {
		better       string
		prev, cur    int
		want         string
		wantNoTrend  bool
		authorTrend  string
		wantDelta    string
		noBetterItem bool
	}{
		{better: "lower", prev: 5, cur: 4, want: "good", wantDelta: "-1"},
		{better: "lower", prev: 5, cur: 6, want: "bad", wantDelta: "1"},
		{better: "higher", prev: 5, cur: 6, want: "good", wantDelta: "1"},
		{better: "higher", prev: 5, cur: 4, want: "bad", wantDelta: "-1"},
		{better: "higher", prev: 5, cur: 5, want: "neutral", wantDelta: "0"},
		{better: "higher", prev: 5, cur: 6, authorTrend: "bad", want: "bad", wantDelta: "1"},
		{noBetterItem: true, prev: 5, cur: 6, wantNoTrend: true, wantDelta: "1"},
	} {
		t.Run(fmt.Sprintf("%s %d to %d %s", tt.better, tt.prev, tt.cur, tt.authorTrend), func(t *testing.T) {
			item := func(v int, extra string) string {
				return fmt.Sprintf(`{"type":"kpis","items":[{"label":"x","value":%d%s}]}`, v, extra)
			}
			extra := ""
			if !tt.noBetterItem {
				extra += fmt.Sprintf(`,"better":%q`, tt.better)
			}
			if tt.authorTrend != "" {
				extra += fmt.Sprintf(`,"trend":%q`, tt.authorTrend)
			}
			out, _, _ := Compare([]byte(`{"blocks":[`+item(tt.cur, extra)+`]}`), []byte(`{"blocks":[`+item(tt.prev, "")+`]}`), 1)
			it := kpi(t, decode(t, out), 0, 0)
			if it["delta"] != json.Number(tt.wantDelta) {
				t.Errorf("delta = %v, want %s", it["delta"], tt.wantDelta)
			}
			if tr, has := it["trend"]; tt.wantNoTrend == has || (has && tr != tt.want) {
				t.Errorf("trend = %v, want %q (none: %v)", tr, tt.want, tt.wantNoTrend)
			}
		})
	}
}

func TestCompareDuplicatesSkipped(t *testing.T) {
	prev := `{"blocks":[{"type":"kpis","title":"A","items":[{"label":"x","value":1},{"label":"x","value":2}]},
	 {"type":"kpis","title":"B","items":[{"label":"y","value":1}]}]}`
	cur := `{"blocks":[{"type":"kpis","title":"A","items":[{"label":"x","value":5}]},
	 {"type":"kpis","title":"B","items":[{"label":"y","value":2},{"label":"y","value":3}]}]}`
	out, _, notes := Compare([]byte(cur), []byte(prev), 1)
	got := decode(t, out)
	for _, p := range [][2]int{{0, 0}, {1, 0}, {1, 1}} {
		if it := kpi(t, got, p[0], p[1]); it["delta"] != nil || it["spark"] != nil {
			t.Errorf("duplicate pair %v was matched: %v", p, it)
		}
	}
	if len(notes) == 0 {
		t.Error("no note for skipped duplicates")
	}
}

func TestCompareSparkGrowsAndCaps(t *testing.T) {
	spec := func(v int) []byte {
		return []byte(fmt.Sprintf(`{"compare":"previous","blocks":[{"type":"kpis","items":[{"label":"x","value":%d}]}]}`, v))
	}
	page := spec(0)
	var meta Meta
	for i := 1; i <= 35; i++ {
		out, m, _ := Compare(spec(i), page, i)
		meta = m
		// What render stores: the amended spec with the stamped _meta.
		var err error
		if page, err = WithMeta(out, Meta{Rev: i + 1, Sparks: m.Sparks, Tables: m.Tables}); err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			sp := kpi(t, decode(t, out), 0, 0)["spark"].([]any)
			if len(sp) != 3 || sp[0] != json.Number("0") || sp[2] != json.Number("2") {
				t.Errorf("after three renders spark = %v", sp)
			}
		}
	}
	sp := kpi(t, decode(t, page), 0, 0)["spark"].([]any)
	if len(sp) != 30 || sp[0] != json.Number("6") || sp[29] != json.Number("35") {
		t.Errorf("capped spark = %v", sp)
	}
	if !reflect.DeepEqual(meta.Sparks, []string{"0.0"}) {
		t.Errorf("sparks = %v", meta.Sparks)
	}
}

func TestCompareSparkTracksReorder(t *testing.T) {
	prev, err := WithMeta([]byte(`{"blocks":[{"type":"kpis","items":[{"label":"x","value":2,"spark":[1,2]}]}]}`),
		Meta{Rev: 2, Sparks: []string{"0.0"}})
	if err != nil {
		t.Fatal(err)
	}
	cur := `{"blocks":[{"type":"text","text":"new first"},{"type":"kpis","items":[{"label":"x","value":3}]}]}`
	out, m, _ := Compare([]byte(cur), prev, 2)
	if sp := kpi(t, decode(t, out), 1, 0)["spark"]; !reflect.DeepEqual(sp, []any{json.Number("1"), json.Number("2"), json.Number("3")}) {
		t.Errorf("spark = %v", sp)
	}
	if !reflect.DeepEqual(m.Sparks, []string{"1.0"}) {
		t.Errorf("sparks = %v", m.Sparks)
	}
}

func TestCompareTables(t *testing.T) {
	tbl := func(title, key, rows string) string {
		return fmt.Sprintf(`{"type":"table","title":%q,%s"columns":[{"key":"id","label":"I"},{"key":"v","label":"V"}],"rows":%s}`, title, key, rows)
	}
	rk := `"row_key":"id",`
	tests := []struct {
		name, prev, cur string
		want            map[string]MetaTable
	}{
		{"link and number keys",
			tbl("T", rk, `[{"id":{"text":"#1","url":"https://x"},"v":1},{"id":7,"v":1},{"id":8,"v":1}]`),
			tbl("T", rk, `[{"id":{"text":"#1","url":"https://y"},"v":1},{"id":7,"v":1.0},{"id":9,"v":1}]`),
			map[string]MetaTable{"0": {New: []string{"9"}, Changed: []string{"#1"}, Gone: 1}}},
		{"absent cell equals null",
			tbl("T", rk, `[{"id":"a","v":null}]`), tbl("T", rk, `[{"id":"a"}]`),
			map[string]MetaTable{"0": {New: []string{}, Changed: []string{}}}},
		{"duplicate keys dropped",
			tbl("T", rk, `[{"id":"a","v":1},{"id":"a","v":2}]`), tbl("T", rk, `[{"id":"a","v":1},{"id":"b","v":1},{"id":"b","v":2}]`),
			map[string]MetaTable{"0": {New: []string{}, Changed: []string{}}}},
		{"no row_key before", tbl("T", "", `[{"id":"a"}]`), tbl("T", rk, `[{"id":"a"}]`), nil},
		{"renamed table", tbl("Old", rk, `[{"id":"a"}]`), tbl("New", rk, `[{"id":"a"}]`), nil},
		{"duplicate titles", tbl("T", rk, `[{"id":"a"}]`), tbl("T", rk, `[{"id":"a"}]`) + "," + tbl("T", rk, `[]`), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, m, _ := Compare([]byte(`{"blocks":[`+tt.cur+`]}`), []byte(`{"blocks":[`+tt.prev+`]}`), 1)
			if !reflect.DeepEqual(m.Tables, tt.want) {
				t.Errorf("tables = %+v, want %+v", m.Tables, tt.want)
			}
		})
	}
}

func TestCompareTableCap(t *testing.T) {
	var rows []string
	for i := range 600 {
		rows = append(rows, fmt.Sprintf(`{"id":"r%d"}`, i))
	}
	spec := func(r string) []byte {
		return []byte(`{"blocks":[{"type":"table","row_key":"id","columns":[{"key":"id","label":"I"}],"rows":[` + r + `]}]}`)
	}
	_, m, _ := Compare(spec(strings.Join(rows, ",")), spec(""), 1)
	if got := len(m.Tables["0"].New); got != 500 {
		t.Errorf("new = %d, want 500", got)
	}
}

func TestComparePreviousDate(t *testing.T) {
	for _, tt := range []struct{ name, prev, want string }{
		{"datetime date", `{"date":"2026-12-08T12:32:00Z"}`, "2026-12-08T12:32:00Z"},
		{"published when date-only", `{"date":"2026-12-08","_meta":{"published":"2026-12-08T09:00:00Z"}}`, "2026-12-08T09:00:00Z"},
		{"date-only", `{"date":"2026-12-08"}`, "2026-12-08"},
		{"none", `{}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, m, _ := Compare([]byte(`{}`), []byte(tt.prev), 4)
			if m.Compare == nil || m.Compare.Rev != 4 || m.Compare.Date != tt.want {
				t.Errorf("compare = %+v", m.Compare)
			}
		})
	}
}

func TestCompareUnreadablePrevious(t *testing.T) {
	cur := []byte(`{"blocks":[]}`)
	out, m, notes := Compare(cur, []byte(`not json`), 2)
	if string(out) != string(cur) || m.Compare != nil || len(notes) != 1 || !strings.Contains(notes[0], "revision 2") {
		t.Errorf("out=%s meta=%+v notes=%v", out, m, notes)
	}
}

func TestSpecFromPage(t *testing.T) {
	page := []byte("<html><script>x</script>" + specOpen + "\n{\"a\":\"\\u003c/script\\u003e\"}\n</script><script>kit</script>")
	spec, err := SpecFromPage(page)
	if err != nil || !strings.Contains(string(spec), `"a"`) {
		t.Fatalf("spec = %s, %v", spec, err)
	}
	for _, bad := range []string{"<html>no spec</html>", specOpen + "{}", specOpen + "nope</script>", specOpen + "[1]</script>"} {
		if _, err := SpecFromPage([]byte(bad)); err == nil {
			t.Errorf("SpecFromPage(%q) = nil error", bad)
		}
	}
}

func TestWantsCompare(t *testing.T) {
	for in, want := range map[string]bool{`{"compare":"previous"}`: true, `{}`: false, `{"compare":"x"}`: false, `nope`: false} {
		if WantsCompare([]byte(in)) != want {
			t.Errorf("WantsCompare(%s) != %v", in, want)
		}
	}
}

// A one-stat hero is compared like a KPI keyed by its block label; a hero of
// several stats is not.
func TestCompareHeroStat(t *testing.T) {
	spec := func(v1, v2 string) []byte {
		return []byte(`{"shape":"scorecard","title":"T","blocks":[
			{"type":"hero","variant":"stat","label":"Errors","items":[{"value":` + v1 + `,"better":"lower"}]},
			{"type":"hero","variant":"stat","items":[{"label":"A","value":` + v2 + `},{"label":"B","value":2}]}]}`)
	}
	out, meta, notes := Compare(spec("0.9", "5"), spec("0.4", "3"), 2)
	if len(notes) != 0 {
		t.Errorf("notes = %v", notes)
	}
	got := decode(t, out)
	one := kpi(t, got, 0, 0)
	if one["delta"] != json.Number("0.5") || one["trend"] != "bad" || !reflect.DeepEqual(one["spark"], []any{json.Number("0.4"), json.Number("0.9")}) {
		t.Errorf("hero stat = %v", one)
	}
	if many := kpi(t, got, 1, 0); many["delta"] != nil || many["spark"] != nil {
		t.Errorf("multi-item hero was compared: %v", many)
	}
	if !reflect.DeepEqual(meta.Sparks, []string{"0.0"}) {
		t.Errorf("sparks = %v", meta.Sparks)
	}
}
