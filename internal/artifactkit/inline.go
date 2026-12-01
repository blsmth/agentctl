package artifactkit

import (
	"regexp"
	"strings"
)

// The inline subset is exactly **bold**, `code` and [label](url), scanned left
// to right per line. kit.js scans the same way and renders it; here only the
// links matter, because a link target must be http(s). Markers do not nest:
// inside a code span or bold run the text is literal, and an unclosed marker
// is literal text.
//
// linkRE is anchored at the scan position. The label has no brackets or
// newline; the url runs to the first ")" and has no space. Both classes are
// ASCII-only so the two validators agree.
var linkRE = regexp.MustCompile(`^\[([^\[\]\n]+)\]\(([^) \t\r\n]*)\)`)

// inlineLinks returns the url of every [label](url) in one line of text.
func inlineLinks(line string) []string {
	var urls []string
	for i := 0; i < len(line); {
		switch {
		case line[i] == '`':
			if j := strings.IndexByte(line[i+1:], '`'); j > 0 {
				i += j + 2
				continue
			}
		case strings.HasPrefix(line[i:], "**"):
			if j := strings.Index(line[i+2:], "**"); j > 0 {
				i += j + 4
				continue
			}
		case line[i] == '[':
			if m := linkRE.FindStringSubmatch(line[i:]); m != nil {
				urls = append(urls, m[2])
				i += len(m[0])
				continue
			}
		}
		i++
	}
	return urls
}

// inlineProblem returns the first problem with the links in s, or "".
func inlineProblem(s string) string {
	for _, line := range strings.Split(s, "\n") {
		for _, u := range inlineLinks(line) {
			if msg := linkURLProblem(u); msg != "" {
				return msg
			}
		}
	}
	return ""
}

// linkURLProblem returns why u is not an acceptable link target, or "". It is
// the one check behind inline [label](url) links and link table cells.
func linkURLProblem(u string) string {
	if !urlRE.MatchString(u) {
		return "link " + quote(u) + " must be an http(s) URL"
	}
	return ""
}
