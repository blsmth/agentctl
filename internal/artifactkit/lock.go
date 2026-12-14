package artifactkit

import "encoding/json"

// DefaultStyle is the theme.style of a spec that sets none.
const DefaultStyle = "quiet"

// StyleOf returns the resolved shape and theme.style of a spec (DefaultStyle
// when it sets none). `artifact render --key` compares it between a page's
// revisions so a keyed page keeps its look. Input that is not a JSON object
// gives empty strings, and the default style.
func StyleOf(spec []byte) (shape, style string) {
	style = DefaultStyle
	var top map[string]any
	if json.Unmarshal(spec, &top) != nil {
		return "", style
	}
	shape = ResolveShape(top)
	if th, _ := top["theme"].(map[string]any); th != nil {
		if s, _ := th["style"].(string); s != "" {
			style = s
		}
	}
	return shape, style
}
