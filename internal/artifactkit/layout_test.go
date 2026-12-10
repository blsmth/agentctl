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
		"js fallback shares buildTab": {kit.JS, "buildTable(cols, rows, { sortable: false })"},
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
	if !strings.Contains(kit.CSS, "ul.items:has(>li[class*=tone-])>li:not([class*=tone-]){") {
		t.Error("missing the plain-item alignment rule")
	}
}
