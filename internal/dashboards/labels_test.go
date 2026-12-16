package dashboards_test

import (
	"encoding/json"
	"regexp"
	"slices"
	"testing"

	"github.com/blsmth/agentctl/internal/dashboards"
)

// Labels each series carries as emitted by internal/metrics (collector.go and
// transitions.go). Every series also gets the configured remote-write/static
// labels, of which the dashboards rely on instance. Keep in sync with the
// metric definitions: a dashboard filtering on a label that is not here selects
// nothing.
var (
	commonLabels = []string{"instance", "job", "project"}
	metricLabels = map[string][]string{
		"agentctl_tokens_total":             {"agent", "direction", "cache_type"},
		"agentctl_tool_use_total":           {"agent", "tool"},
		"agentctl_turns_total":              {"agent", "model"},
		"agentctl_context_pct":              {"agent"},
		"agentctl_cost_estimate_dollars":    {"agent", "model"},
		"agentctl_agents_spawned_total":     {"agent_name"},
		"agentctl_sessions_completed_total": {"agent_name", "exit_state"},
		"agentctl_state_transitions_total":  {"from_state", "to_state", "agent_name"},
		"agentctl_tool_uses_total":          {"tool_name", "agent_name"},
		"agentctl_failures_total":           {"agent_name"},
		"agentctl_agents_active":            {"state"},
		"agentctl_monitor_uptime_seconds":   {},
		"agentctl_session_duration_seconds": {"agent_name"},
		"agentctl_blocked_duration_seconds": {"agent_name"},
		"agentctl_working_duration_seconds": {"agent_name"},
	}
	histograms = []string{
		"agentctl_session_duration_seconds",
		"agentctl_blocked_duration_seconds",
		"agentctl_working_duration_seconds",
	}
	selectorRe = regexp.MustCompile(`(agentctl_[a-z_]+?)(?:\{([^}]*)\})?(?:\[|\)|$|\s)`)
	matcherRe  = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)\s*(?:=~|!~|!=|=)`)
	byRe       = regexp.MustCompile(`by\s*\(([^)]*)\)`)
	legendRe   = regexp.MustCompile(`\{\{\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*\}\}`)
	varQueryRe = regexp.MustCompile(`label_values\(\s*([a-z_]+)\s*,\s*([a-zA-Z_]+)\s*\)`)
)

// labelsFor returns the labels of a (possibly _bucket/_sum/_count) series name.
func labelsFor(name string) ([]string, bool) {
	if l, ok := metricLabels[name]; ok {
		return append(slices.Clone(l), commonLabels...), true
	}
	for _, h := range histograms {
		switch name {
		case h + "_bucket":
			return append(append(slices.Clone(metricLabels[h]), "le"), commonLabels...), true
		case h + "_sum", h + "_count":
			return append(slices.Clone(metricLabels[h]), commonLabels...), true
		}
	}
	return nil, false
}

type panel struct {
	Title   string `json:"title"`
	Panels  []panel
	Targets []struct {
		Expr   string `json:"expr"`
		Legend string `json:"legendFormat"`
	} `json:"targets"`
}

type board struct {
	Panels     []panel `json:"panels"`
	Templating struct {
		List []struct {
			Name       string `json:"name"`
			Definition string `json:"definition"`
			Query      any    `json:"query"`
		} `json:"list"`
	} `json:"templating"`
}

func TestDashboardQueriesUseExistingLabels(t *testing.T) {
	for _, name := range dashboards.List() {
		t.Run(name, func(t *testing.T) {
			data, err := dashboards.Get(name)
			if err != nil {
				t.Fatal(err)
			}
			var b board
			if err := json.Unmarshal(data, &b); err != nil {
				t.Fatal(err)
			}

			checkSel := func(where, expr string) {
				t.Helper()
				var seen []string
				for _, m := range selectorRe.FindAllStringSubmatch(expr, -1) {
					series := m[1]
					have, ok := labelsFor(series)
					if !ok {
						t.Errorf("%s: unknown metric %q", where, series)
						continue
					}
					seen = append(seen, series)
					for _, lm := range matcherRe.FindAllStringSubmatch(m[2], -1) {
						if !slices.Contains(have, lm[1]) {
							t.Errorf("%s: %s has no label %q (has %v)", where, series, lm[1], have)
						}
					}
				}
				if len(seen) == 0 && expr != "" {
					t.Errorf("%s: no agentctl metric found in %q", where, expr)
				}
				// by (...) labels must exist on at least one metric in the expr.
				for _, bm := range byRe.FindAllStringSubmatch(expr, -1) {
					for _, l := range regexp.MustCompile(`[a-zA-Z_][a-zA-Z0-9_]*`).FindAllString(bm[1], -1) {
						found := false
						for _, s := range seen {
							if have, _ := labelsFor(s); slices.Contains(have, l) {
								found = true
							}
						}
						if !found {
							t.Errorf("%s: by (%s) uses label absent from %v", where, l, seen)
						}
					}
				}
				_ = seen
			}

			var walk func(ps []panel)
			walk = func(ps []panel) {
				for _, p := range ps {
					for _, tg := range p.Targets {
						where := p.Title + " / " + tg.Expr
						checkSel(where, tg.Expr)
						// Legend labels must exist on the queried series
						// (unless an aggregation reshapes them, then the by
						// check above covers it).
						if byRe.MatchString(tg.Expr) {
							continue
						}
						var seen []string
						for _, m := range selectorRe.FindAllStringSubmatch(tg.Expr, -1) {
							seen = append(seen, m[1])
						}
						for _, lm := range legendRe.FindAllStringSubmatch(tg.Legend, -1) {
							found := false
							for _, s := range seen {
								if have, _ := labelsFor(s); slices.Contains(have, lm[1]) {
									found = true
								}
							}
							if !found {
								t.Errorf("%s: legend {{%s}} not a label of %v", where, lm[1], seen)
							}
						}
					}
					walk(p.Panels)
				}
			}
			walk(b.Panels)

			for _, v := range b.Templating.List {
				if v.Definition == "" {
					continue
				}
				m := varQueryRe.FindStringSubmatch(v.Definition)
				if m == nil {
					continue
				}
				have, ok := labelsFor(m[1])
				if !ok {
					t.Errorf("variable %s: unknown metric %q", v.Name, m[1])
				} else if !slices.Contains(have, m[2]) {
					t.Errorf("variable %s: %s has no label %q", v.Name, m[1], m[2])
				}
			}
		})
	}
}

// Every panel query in a dashboard that defines an instance variable must use it.
func TestDashboardQueriesUseInstanceVariable(t *testing.T) {
	for _, name := range dashboards.List() {
		t.Run(name, func(t *testing.T) {
			data, _ := dashboards.Get(name)
			var b board
			if err := json.Unmarshal(data, &b); err != nil {
				t.Fatal(err)
			}
			hasVar := false
			for _, v := range b.Templating.List {
				hasVar = hasVar || v.Name == "instance"
			}
			if !hasVar {
				return
			}
			for _, p := range b.Panels {
				for _, tg := range p.Targets {
					if !regexp.MustCompile(`instance=~\\?"\$instance\\?"`).MatchString(tg.Expr) {
						t.Errorf("%s: query does not filter on $instance: %s", p.Title, tg.Expr)
					}
				}
			}
		})
	}
}
