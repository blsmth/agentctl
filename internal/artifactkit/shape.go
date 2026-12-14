package artifactkit

import "fmt"

// kindShape maps the older spec field kind to the shape it stands for.
var kindShape = map[string]string{
	"report":     "briefing",
	"dashboard":  "board",
	"comparison": "comparison",
	"diagram":    "gallery",
}

// ResolveShape returns the page shape of a spec: the declared shape, else the
// alias of the older kind, else "". It mirrors resolveShape in kit.js. It does
// not check that the two agree; Validate reports a mismatch.
func ResolveShape(spec map[string]any) string {
	if s, _ := spec["shape"].(string); isShape(s) {
		return s
	}
	k, _ := spec["kind"].(string)
	return kindShape[k]
}

// checkShape reports a spec with neither shape nor kind, and one whose shape
// and kind disagree. An invalid value of either is checkField's to report.
func checkShape(spec map[string]any, errs *Errors) {
	shape, hasShape := spec["shape"]
	kind, hasKind := spec["kind"]
	if !hasShape && !hasKind {
		*errs = append(*errs, Error{"shape", "shape is required (or the older kind)"})
		return
	}
	s, _ := shape.(string)
	k, _ := kind.(string)
	if want, ok := kindShape[k]; ok && s != "" && isShape(s) && want != s {
		*errs = append(*errs, Error{"shape", fmt.Sprintf("shape %q does not match kind %q; remove kind", s, k)})
	}
}

func isShape(s string) bool {
	for _, known := range shapes {
		if s == known {
			return true
		}
	}
	return false
}
