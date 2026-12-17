package codexhome

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
)

// group is a hooks.json matcher group as agentctl writes it.
type group struct {
	Matcher string    `json:"matcher,omitempty"`
	Hooks   []handler `json:"hooks"`
}

type handler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout,omitempty"`
}

// placed is where a hook ended up in hooks.json: its matcher group index.
type placed struct {
	Hook  Hook
	Group int
}

// isAgentctlGroup reports whether raw is a matcher group whose handlers are
// all agentctl's.
func isAgentctlGroup(raw json.RawMessage) bool {
	var g struct {
		Hooks []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if json.Unmarshal(raw, &g) != nil || len(g.Hooks) == 0 {
		return false
	}
	for _, h := range g.Hooks {
		if !IsAgentctlCommand(h.Command) {
			return false
		}
	}
	return true
}

// mergeHooks returns hooks.json content with agentctl's groups set to
// hooks, and where each hook landed. Everything else in the file (the user's
// groups, other top-level keys) is kept. agentctl's groups go after the
// user's for each event. They are written there from the start, so the
// user's group indices (part of Codex's trust keys) do not move unless the
// user later added a group after agentctl's: that group then moves up and
// Codex asks to review it once. changed is false when the content already
// matches.
func mergeHooks(data []byte, hooks []Hook) (out []byte, where []placed, changed bool, err error) {
	top := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &top); err != nil {
			return nil, nil, false, fmt.Errorf("parsing %s: %w", HooksFile, err)
		}
	}
	events := map[string][]json.RawMessage{}
	if raw, ok := top["hooks"]; ok && len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		if err := json.Unmarshal(raw, &events); err != nil {
			return nil, nil, false, fmt.Errorf("parsing %s hooks: %w", HooksFile, err)
		}
	}

	byEvent := map[string][]Hook{}
	var order []string
	for _, h := range hooks {
		if _, ok := byEvent[h.Event]; !ok {
			order = append(order, h.Event)
		}
		byEvent[h.Event] = append(byEvent[h.Event], h)
	}
	// Events agentctl no longer registers keep no stale agentctl group.
	for ev := range events {
		if _, ok := byEvent[ev]; !ok {
			order = append(order, ev)
		}
	}
	slices.Sort(order)

	for _, ev := range order {
		want := byEvent[ev]
		groups := events[ev]
		// The user's groups keep their order; agentctl's go after them. When
		// agentctl's already form the tail, the user's indices are unchanged.
		var next []json.RawMessage
		for _, g := range groups {
			if !isAgentctlGroup(g) {
				next = append(next, g)
			}
		}
		for _, h := range want {
			g := group{Matcher: h.Matcher, Hooks: []handler{{Type: "command", Command: h.Command, Timeout: h.Timeout}}}
			b, err := json.Marshal(g)
			if err != nil {
				return nil, nil, false, err
			}
			where = append(where, placed{Hook: h, Group: len(next)})
			next = append(next, b)
		}
		if !sameGroups(groups, next) {
			changed = true
		}
		if len(next) == 0 {
			delete(events, ev)
		} else {
			events[ev] = next
		}
	}
	if !changed {
		return data, where, false, nil
	}
	rawEvents, err := json.Marshal(events)
	if err != nil {
		return nil, nil, false, err
	}
	top["hooks"] = rawEvents
	out, err = json.MarshalIndent(top, "", "  ")
	if err != nil {
		return nil, nil, false, err
	}
	return append(out, '\n'), where, true, nil
}

// sameGroups compares two group lists by their compacted JSON.
func sameGroups(a, b []json.RawMessage) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		var x, y bytes.Buffer
		if json.Compact(&x, a[i]) != nil || json.Compact(&y, b[i]) != nil {
			return false
		}
		if !bytes.Equal(x.Bytes(), y.Bytes()) {
			return false
		}
	}
	return true
}

// installedHooks reads where agentctl's hooks sit in hooks.json data, in
// order, for the health check.
func installedHooks(data []byte) ([]placed, error) {
	var top struct {
		Hooks map[string][]json.RawMessage `json:"hooks"`
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", HooksFile, err)
	}
	var out []placed
	for ev, groups := range top.Hooks {
		for i, raw := range groups {
			if !isAgentctlGroup(raw) {
				continue
			}
			var g group
			if err := json.Unmarshal(raw, &g); err != nil {
				continue
			}
			for _, h := range g.Hooks {
				out = append(out, placed{Hook: Hook{Event: ev, Matcher: g.Matcher, Command: h.Command, Timeout: h.Timeout}, Group: i})
			}
		}
	}
	return out, nil
}
