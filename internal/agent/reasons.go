package agent

import (
	"fmt"
	"path/filepath"
)

// ShadowMessage is the warning for a project-local agent that replaces a
// global one of the same name, or "" when a shadows nothing. Dispatch prints
// it at launch and `agents lint` reports it, from this one text.
func ShadowMessage(a Agent) string {
	if a.Shadows == "" {
		return ""
	}
	return fmt.Sprintf("agent %q is defined by project file %s, which shadows your global agent %s",
		a.Name, a.FilePath, a.Shadows)
}

// BaseCheck judges a's resolved base (a.BasePath != "") the way a launch
// does. trusted is false when the base must not be injected; msg says why
// (or, with trusted true, "" or a warning about a base that shadows a global
// agent). A base is never less trusted than its child: a global agent gets
// only a global base.
func BaseCheck(a Agent, agents []Agent) (trusted bool, msg string) {
	if IsRegistryFile(a.BasePath) {
		return true, ""
	}
	if IsRegistryFile(a.FilePath) {
		return false, fmt.Sprintf("global agent %q extends %q, which resolves to %s outside your global agents dir; the base is not loaded",
			a.Name, a.BaseName, a.BasePath)
	}
	for _, b := range agents {
		if b.FilePath == a.BasePath && b.Shadows != "" {
			return true, fmt.Sprintf("agent %q extends %q, defined by project file %s, which shadows your global agent %s",
				a.Name, b.Name, b.FilePath, b.Shadows)
		}
	}
	return true, ""
}

// UnresolvedExtendsReason says why a.Extends found no base (a.BasePath is
// empty), mirroring resolveExtends.
func UnresolvedExtendsReason(a Agent) string {
	if a.Extends == a.Name {
		return fmt.Sprintf("agent %q extends itself", a.Name)
	}
	return fmt.Sprintf("base %q not found: no agent of that name, and %s is missing or a symlink",
		a.Extends, filepath.Join(registryDir(), a.Extends+".md"))
}

// RegistryIndexPath is the agent-registry.md table beside the global agent
// files.
func RegistryIndexPath() string {
	return filepath.Join(registryDir(), "agent-registry.md")
}
