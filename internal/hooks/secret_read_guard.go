package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/blsmth/agentctl/internal/paths"
)

// secretReadTools are the file-reading tools secretReadTarget checks. Grep
// and Glob search a tree, so a search rooted above the secret dir reaches
// it too; Read opens one path.
var secretReadTools = map[string]bool{"Read": true, "Grep": true, "Glob": true}

// hostsSecretDir is the dir holding remote-host controller credentials,
// <StateDir>/serve/hosts (written only by `agentctl host add`).
func hostsSecretDir() string {
	dir := serveStateDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(dir), "hosts")
}

// secretReadTarget returns the path a Read, Grep or Glob call would read
// when it reaches the remote-host credential dir (hostsSecretDir), else "".
// A Read must name the dir or a path inside it; a Grep or Glob also counts
// when it searches from the dir or any directory above it, since it would
// descend into it. Relative paths resolve against cwd (the hook's working
// directory), a Glob's pattern prefix is joined to its path, and symlinks,
// case-insensitive spellings and hard links to the dir are caught by
// comparing the files themselves. The Bash side of the same rule is
// checkServeTamper (serveFileRef covers the whole serve state dir).
func secretReadTarget(toolName string, rawInput json.RawMessage, cwd string) string {
	if !secretReadTools[toolName] || len(rawInput) == 0 {
		return ""
	}
	secret := hostsSecretDir()
	if secret == "" {
		return ""
	}
	var in struct {
		FilePath string `json:"file_path"`
		Path     string `json:"path"`
		Pattern  string `json:"pattern"`
		Glob     string `json:"glob"`
	}
	if err := json.Unmarshal(rawInput, &in); err != nil {
		return ""
	}
	var target string
	switch toolName {
	case "Read":
		target = in.FilePath
		if target == "" {
			return ""
		}
	case "Grep":
		target = in.Path
		if globClimbs(in.Glob) {
			return in.Glob
		}
	case "Glob":
		if globClimbs(in.Pattern) {
			return in.Pattern
		}
		target = globRoot(in.Path, in.Pattern)
	}
	p := resolveToolPath(target, cwd)
	if p == "" {
		return ""
	}
	if pathWithin(p, secret) {
		return p
	}
	if toolName != "Read" && pathWithin(secret, p) {
		return p
	}
	return ""
}

// globClimbs reports whether a glob has a ".." path segment after its first
// wildcard. The root is the literal prefix before the wildcard, so
// "/tmp/*/../x" would be rooted at /tmp yet can match files above or beside
// it; the root check cannot bound such a pattern, so it is denied outright.
// A ".." before the first wildcard is cleaned by the root resolution.
func globClimbs(pattern string) bool {
	i := strings.IndexAny(pattern, "*?[{")
	if i < 0 {
		return false
	}
	// Brace alternatives ("{..,x}") expand into path segments, so split on
	// their delimiters too.
	toks := strings.FieldsFunc(pattern[i:], func(r rune) bool {
		return r == '/' || r == '{' || r == '}' || r == ','
	})
	return slices.Contains(toks, "..")
}

// globRoot is the directory a Glob call searches from: the pattern's
// leading literal directories joined to path (an absolute pattern ignores
// path).
func globRoot(path, pattern string) string {
	pattern = expandTilde(pattern)
	lit := pattern
	if i := strings.IndexAny(pattern, "*?[{"); i >= 0 {
		lit = pattern[:i]
		// Keep whole directories only: "a/b*" searches from "a".
		if j := strings.LastIndex(lit, "/"); j >= 0 {
			lit = lit[:j+1]
		} else {
			lit = ""
		}
	}
	if filepath.IsAbs(lit) {
		return lit
	}
	if path == "" {
		return lit
	}
	return filepath.Join(expandTilde(path), lit)
}

// resolveToolPath makes p absolute against cwd (or the process's working
// directory) after expanding ~. An empty p is cwd itself.
func resolveToolPath(p, cwd string) string {
	p = expandTilde(p)
	if !filepath.IsAbs(p) {
		base := cwd
		if base == "" {
			wd, err := os.Getwd()
			if err != nil {
				return ""
			}
			base = wd
		}
		p = filepath.Join(base, p)
	}
	return filepath.Clean(p)
}

// expandTilde is paths.ExpandHome plus a bare "~".
func expandTilde(p string) string {
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	return paths.ExpandHome(p)
}

// pathWithin reports whether p is dir or lies inside it: by name, with
// symlinks resolved, and by file identity (os.SameFile on p and each of its
// ancestors), which catches case-insensitive spellings and links that name
// resolution misses.
func pathWithin(p, dir string) bool {
	dir = filepath.Clean(dir)
	if underDir(p, dir) {
		return true
	}
	rp, rd := resolveExistingPrefix(p), resolveExistingPrefix(dir)
	if underDir(rp, rd) || underDir(rp, dir) || underDir(p, rd) {
		return true
	}
	di, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for d := rp; ; {
		if fi, err := os.Stat(d); err == nil && os.SameFile(fi, di) {
			return true
		}
		parent := filepath.Dir(d)
		if parent == d {
			return false
		}
		d = parent
	}
}

// secretReadDenyReason is shown to the model when it tries to read the
// remote-host credentials.
func secretReadDenyReason(path string) string {
	return fmt.Sprintf("\U0001F6D1 BLOCKED: %s holds (or searches) agentctl's remote-host controller credentials. "+
		"Agents may not read them: use `agentctl host list` or `agentctl host doctor <name>` to inspect paired hosts.", path)
}
