package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/blsmth/agentctl/internal/agentlint"
	"github.com/blsmth/agentctl/internal/config"
)

// RunAgentsLint implements `agentctl agents lint`: one line per finding
// (project agents first), then an "N errors, M warnings" line, or a JSON
// object with --json. It returns the error count; the caller exits non-zero
// when it is above zero.
func RunAgentsLint(w io.Writer, jsonOut bool) (int, error) {
	cwd, _ := os.Getwd()
	findings, err := agentlint.Run(config.Load(), cwd)
	if err != nil {
		return 0, err
	}
	return writeAgentsLint(w, findings, jsonOut)
}

func writeAgentsLint(w io.Writer, findings []agentlint.Finding, jsonOut bool) (int, error) {
	errs, warns := agentlint.Count(findings)
	if jsonOut {
		if findings == nil {
			findings = []agentlint.Finding{}
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return errs, enc.Encode(struct {
			Findings []agentlint.Finding `json:"findings"`
			Errors   int                 `json:"errors"`
			Warnings int                 `json:"warnings"`
		}{findings, errs, warns})
	}
	for _, f := range findings {
		fmt.Fprintln(w, f)
	}
	fmt.Fprintf(w, "%d errors, %d warnings\n", errs, warns)
	return errs, nil
}

// printAgentsLintHealth adds the `agents lint` summary to `agentctl health`.
func printAgentsLintHealth(w io.Writer, cwd string) {
	findings, err := agentlint.Run(config.Load(), cwd)
	if err != nil {
		fmt.Fprintf(w, "Lint:    could not lint agents: %v\n", err)
		return
	}
	errs, warns := agentlint.Count(findings)
	state := "ok"
	if errs > 0 {
		state = "error"
	} else if warns > 0 {
		state = "warn"
	}
	fmt.Fprintf(w, "Lint:    %s: agents lint: %d errors, %d warnings (agentctl agents lint)\n", state, errs, warns)
}
