package dispatch

import (
	"errors"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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

func TestSpecKeyRepoBoundsAndRemembersFailure(t *testing.T) {
	old := specKeyLookupTimeout
	specKeyLookupTimeout = 20 * time.Millisecond
	t.Cleanup(func() { specKeyLookupTimeout = old })
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	var calls atomic.Int32
	stubRunner(t, func(string, string, ...string) ([]byte, error) {
		calls.Add(1)
		<-release
		return []byte("o/r"), nil
	})
	dir := remoteRepo(t, "https://github.com/fork/repo.git")
	facts := launchFacts{WorkDir: dir, RepoDir: dir}
	for range 2 {
		slug, fromRemote := specKeyRepo(Request{}, facts)
		if slug != "fork/repo" || !fromRemote {
			t.Fatalf("specKeyRepo = %q, %v; want the remote fallback", slug, fromRemote)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("gh calls = %d, want 1 (timeout remembered)", n)
	}
}
