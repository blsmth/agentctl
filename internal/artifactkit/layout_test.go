package artifactkit

import (
	"strings"
	"testing"

	"github.com/blsmth/agentctl/plugin/skills/artifacts/kit"
)

// TestTableLayoutRules guards the phone layout: the pinned first column, its
// print reset, and the KPI breakdown label truncation.
func TestTableLayoutRules(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"css pins first column":       {kit.CSS, "th.pin,td.pin{position:sticky;left:0;background:var(--bg)"},
		"css pinned header opaque":    {kit.CSS, "thead th.pin{z-index:2;background:var(--card)}"},
		"css print drops the pin":     {kit.CSS, "th.pin,td.pin,thead th.pin{position:static;box-shadow:none}"},
		"css kpi label truncation":    {kit.CSS, ".kpi .breakdown .lab.trunc{white-space:nowrap;overflow:hidden;text-overflow:ellipsis}"},
		"js pins only multi-column":   {kit.JS, "i === 0 && vis.length > 1"},
		"js kpi label has title":      {kit.JS, "lab.title = String(r.label)"},
		"js fallback shares buildTab": {kit.JS, "buildTable(cols, rows, { sortable: false, layout: \"table\" })"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(tc.src, tc.want) {
				t.Errorf("missing %q", tc.want)
			}
		})
	}
}

// TestTableCardsAndCap guards K4: no inner scroll box or sticky header on
// tables, the row cap button, and the print reset to a ruled, borderless table.
func TestTableCardsAndCap(t *testing.T) {
	for _, bad := range []string{"max-height:70vh", "max-height:60vh", "thead th{position:sticky"} {
		if strings.Contains(kit.CSS, bad) {
			t.Errorf("kit.css still has %q", bad)
		}
	}
	for name, tc := range map[string]struct{ src, want string }{
		"css card rule":          {kit.CSS, ".rowcard{border-top:1px solid var(--line);padding:10px 0"},
		"css card tone bar":      {kit.CSS, ".rowcard.tone-warn{background:color-mix(in srgb,var(--warn) 12%,var(--bg));box-shadow:inset 3px 0 0 var(--warn)"},
		"css print borderless":   {kit.CSS, "  .table-wrap{overflow:visible;border:0}\n  thead th{border-bottom:1px solid var(--line)}"},
		"css print hides button": {kit.CSS, ".table-controls,.count-note,.show-all{display:none}"},
		"css sort controls 44px": {kit.CSS, ".table-controls .sortctl select,.table-controls .dirbtn{min-height:44px}"},
		"js caps at 20 and 8":    {kit.JS, "var ROW_CAP = 20, CARD_CAP = 8;"},
		"js button has aria":     {kit.JS, `moreBtn.setAttribute("aria-expanded"`},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(tc.src, tc.want) {
				t.Errorf("missing %q", tc.want)
			}
		})
	}
}

// TestListToneBarOrder guards the list tone bars: the transparent border rule
// for toned items must come before the colour rules at the same specificity,
// and the :has() rule that aligns plain items must only match plain items
// (a :has() selector counts as its most specific argument and would otherwise
// beat the colour rules and blank every bar).
func TestListToneBarOrder(t *testing.T) {
	base := strings.Index(kit.CSS, "ul.items li[class*=tone-]{padding-left:12px;border-left:3px solid transparent}")
	if base < 0 {
		t.Fatal("missing the toned-item border rule")
	}
	for _, tone := range []string{"info", "good", "warn", "bad"} {
		i := strings.Index(kit.CSS, "ul.items li.tone-"+tone+"{border-left-color:")
		if i < 0 || i < base {
			t.Errorf("tone-%s colour rule missing or before the transparent border rule", tone)
		}
	}
	if strings.Contains(kit.CSS, "ul.items:has(li[class*=tone-]) li{") {
		t.Error("a :has() rule matching toned items outranks the tone colour rules")
	}
	if !strings.Contains(kit.CSS, ".block:has(ul.items>li[class*=tone-]) ul.items>li:not([class*=tone-]){") {
		t.Error("missing the plain-item alignment rule")
	}
}
