// Command agentctl is a tmux-native command center for coding agents.
// All code lives in internal/cli; this stub exists so `go install
// github.com/blsmth/agentctl@latest` and `go build .` keep working.
package main

import "github.com/blsmth/agentctl/internal/cli"

// Set by ldflags (justfile, .goreleaser.yaml: -X main.version etc.).
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	cli.Main(cli.Build{Version: version, Commit: commit, Date: date})
}
