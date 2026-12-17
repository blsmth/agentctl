package dispatch

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// remoteRepo is a git checkout whose origin remote is url.
func remoteRepo(t *testing.T, url string) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", url}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func TestSpecKeyRepoMatchesIssueResolver(t *testing.T) {
	const qualifier = "(from the git remote; may differ in a fork)"
	ghOK := func(string, string, ...string) ([]byte, error) { return []byte("Upstream/Repo\n"), nil }
	ghFail := func(string, string, ...string) ([]byte, error) { return nil, errors.New("gh: not logged in") }
	tests := []struct {
		name      string
		reqSlug   string
		remote    string
		gh        commandRunner
		wantKey   string // "" = generic line
		qualified bool
		wantCalls int
	}{
		{"gh wins over a fork remote", "", "https://github.com/fork/repo.git", ghOK, "ticket-upstream__repo-<N>-spec", false, 1},
		{"gh failing falls back to the remote", "", "git@github.com:fork/repo.git", ghFail, "ticket-fork__repo-<N>-spec", true, 1},
		{"req slug skips gh", "o/r", "https://github.com/fork/repo.git", ghOK, "ticket-o__r-<N>-spec", false, 0},
		{"nothing resolves", "", "", ghFail, "", false, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := stubRunner(t, tt.gh)
			dir := t.TempDir()
			if tt.remote != "" {
				dir = remoteRepo(t, tt.remote)
			}
			facts := launchFacts{WorkDir: dir, RepoDir: dir}
			slug, fromRemote := specKeyRepo(Request{RepoSlug: tt.reqSlug}, facts)
			got := scopeTicketSpecKey(preambleFor(RoleOrchestrator), slug, fromRemote)
			if *calls != tt.wantCalls {
				t.Errorf("gh calls = %d, want %d", *calls, tt.wantCalls)
			}
			if tt.wantKey == "" {
				if !strings.Contains(got, ticketSpecKeyLine) {
					t.Errorf("want the generic line:\n%s", got)
				}
				return
			}
			if !strings.Contains(got, "`"+tt.wantKey+"`") {
				t.Errorf("hint lacks %s:\n%s", tt.wantKey, got)
			}
			if strings.Contains(got, qualifier) != tt.qualified {
				t.Errorf("qualifier present = %v, want %v", !tt.qualified, tt.qualified)
			}
		})
	}
}
