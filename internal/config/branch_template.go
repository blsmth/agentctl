package config

import "path/filepath"

// BranchTemplates are the dispatch branch-name templates that apply to one
// repository (see DispatchConfig.BranchTemplate).
type BranchTemplates struct {
	// Issue is the template for an issue launch; "" keeps the built-in
	// agent/<agent>/issue-<N> scheme.
	Issue string
	// Adhoc is the template for a ticketless launch (ad-hoc prompt, bare
	// session); "" falls back to Issue.
	Adhoc string
}

// BranchTemplatesFor returns the branch templates for a dispatch into the
// repository rooted at repoRoot: that repository's own
// <repoRoot>/.agentctl/config.json dispatch keys over the global config's.
//
// It deliberately does not use Load's project layer, which is the
// dispatching session's project: an orchestrator in one repo dispatching
// --dir into another must get the target repo's branch names.
func BranchTemplatesFor(repoRoot string) BranchTemplates {
	d := loadFromPath(globalConfigPath).Dispatch
	if repoRoot != "" {
		if p := filepath.Join(repoRoot, ".agentctl", "config.json"); p != globalConfigPath {
			pd := loadFromPath(p).Dispatch
			if pd.BranchTemplate != "" {
				d.BranchTemplate = pd.BranchTemplate
			}
			if pd.AdhocBranchTemplate != "" {
				d.AdhocBranchTemplate = pd.AdhocBranchTemplate
			}
		}
	}
	return BranchTemplates{Issue: d.BranchTemplate, Adhoc: d.AdhocBranchTemplate}
}
