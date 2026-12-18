package remotedispatch

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/windowstate"
)

func testJob() Job {
	return Job{
		Dir: "/home/u/code/agentctl", Repo: "blsmth/agentctl", Mode: ModeIssue, Issue: 42,
		Spec:   &ctxstore.Entry{Key: "ticket-blsmth__agentctl-42-spec", Content: "the spec"},
		Agent:  "go-engineer",
		Parent: windowstate.RemoteParent{ControllerID: "d1", Window: "@12", SessionID: "s-1", Agent: "orchestrator"},
	}
}

func TestJobRoundTrip(t *testing.T) {
	dir := t.TempDir()
	id, err := WriteJob(dir, testJob())
	if err != nil {
		t.Fatal(err)
	}
	if !ValidJobID(id) {
		t.Fatalf("id %q is not valid", id)
	}
	fi, err := os.Stat(filepath.Join(JobsDir(dir), id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("job mode = %v, want 0600", fi.Mode().Perm())
	}
	got, err := ConsumeJob(dir, id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got.Spec == nil || got.Spec.Content != "the spec" || got.Parent.Window != "@12" || got.Issue != 42 {
		t.Errorf("job = %+v", got)
	}
	// Single use: the file is gone.
	if _, err := ConsumeJob(dir, id, time.Now()); err == nil || !strings.Contains(err.Error(), "no such job") {
		t.Errorf("second consume err = %v, want no such job", err)
	}
}

func TestConsumeJobRefusals(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, dir string) string
		at      time.Duration
		wantErr string
	}{
		{name: "invalid id", setup: func(*testing.T, string) string { return "../../etc/passwd" }, wantErr: "invalid job id"},
		{name: "no jobs dir", setup: func(*testing.T, string) string { return strings.Repeat("a", 32) }, wantErr: "job dir"},
		{name: "made-up job", setup: func(t *testing.T, dir string) string {
			t.Helper()
			if err := os.MkdirAll(JobsDir(dir), 0o700); err != nil {
				t.Fatal(err)
			}
			return strings.Repeat("b", 32)
		}, wantErr: "no such job"},
		{name: "stale", setup: func(t *testing.T, dir string) string {
			t.Helper()
			id, err := WriteJob(dir, testJob())
			if err != nil {
				t.Fatal(err)
			}
			return id
		}, at: JobTTL + time.Minute, wantErr: "stale"},
		{name: "loose mode", setup: func(t *testing.T, dir string) string {
			t.Helper()
			id, err := WriteJob(dir, testJob())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(filepath.Join(JobsDir(dir), id+".json"), 0o644); err != nil {
				t.Fatal(err)
			}
			return id
		}, wantErr: "mode"},
		{name: "symlink", setup: func(t *testing.T, dir string) string {
			t.Helper()
			if err := os.MkdirAll(JobsDir(dir), 0o700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(t.TempDir(), "job.json")
			if err := os.WriteFile(target, []byte(`{"dir":"/x","mode":"adhoc"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			id := strings.Repeat("c", 32)
			if err := os.Symlink(target, filepath.Join(JobsDir(dir), id+".json")); err != nil {
				t.Fatal(err)
			}
			return id
		}, wantErr: "opening job"},
		{name: "unknown field", setup: func(t *testing.T, dir string) string {
			t.Helper()
			if err := os.MkdirAll(JobsDir(dir), 0o700); err != nil {
				t.Fatal(err)
			}
			id := strings.Repeat("d", 32)
			if err := os.WriteFile(filepath.Join(JobsDir(dir), id+".json"), []byte(`{"dir":"/x","mode":"adhoc","review_pr":3}`), 0o600); err != nil {
				t.Fatal(err)
			}
			return id
		}, wantErr: "decoding job"},
		{name: "bad mode", setup: func(t *testing.T, dir string) string {
			t.Helper()
			if err := os.MkdirAll(JobsDir(dir), 0o700); err != nil {
				t.Fatal(err)
			}
			id := strings.Repeat("e", 32)
			if err := os.WriteFile(filepath.Join(JobsDir(dir), id+".json"), []byte(`{"dir":"/x","mode":"review-pr"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			return id
		}, wantErr: "unknown mode"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			id := tt.setup(t, dir)
			_, err := ConsumeJob(dir, id, time.Now().Add(tt.at))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
			if ValidJobID(id) {
				if _, err := os.Lstat(filepath.Join(JobsDir(dir), id+".json")); err == nil {
					t.Error("refused job file left behind")
				}
			}
		})
	}
}

func TestParseOutput(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("agentctl: warning: something\n")
	if err := WriteLaunched(&b, Launched{HostSession: "agentctl-proj", WindowID: "@7", SessionID: "u-1"}); err != nil {
		t.Fatal(err)
	}
	b.WriteString(`dispatch-result: {"window":"@7","agent":"go-engineer"}` + "\n")
	l, res, err := ParseOutput(b.String())
	if err != nil {
		t.Fatal(err)
	}
	if l != (Launched{HostSession: "agentctl-proj", WindowID: "@7", SessionID: "u-1"}) || string(res) != `{"window":"@7","agent":"go-engineer"}` {
		t.Errorf("got %+v %s", l, res)
	}
	for _, out := range []string{
		"",
		`dispatch-result: {"window":"@7"}`,
		LaunchedPrefix + `{"window_id":"@7"}`,
		LaunchedPrefix + `{}` + "\ndispatch-result: not json",
	} {
		if _, _, err := ParseOutput(out); err == nil {
			t.Errorf("ParseOutput(%q) = nil error", out)
		}
	}
}
