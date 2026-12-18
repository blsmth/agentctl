// Package remotedispatch hands a paired controller's dispatch from
// `agentctl serve` (POST /v1/remote/dispatch) to the hidden
// `agentctl remote-dispatch-run` helper that launches it, and the helper's
// answer back.
//
// Serve validates the request, writes it as a single-use job file under its
// own state dir (<serve dir>/remote-dispatch/<id>.json, 0600) and runs the
// helper with the job ID. The helper reads the job only from that dir, which
// agents cannot write (the serve tamper and edit guards), and removes it
// before launching. So running the helper by hand with a made-up job launches
// nothing: the only jobs it accepts are ones serve wrote after its own scope,
// allow_write and validation checks.
package remotedispatch

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/safefs"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// Modes of a remote dispatch.
const (
	ModeIssue = "issue"
	ModeAdhoc = "adhoc"
)

// JobsDirName is the job dir under the serve state dir.
const JobsDirName = "remote-dispatch"

// JobTTL is how old a job file may be when the helper reads it. Serve
// starts the helper right after writing the job, so anything older is a
// leftover (serve crashed between the two), never launched.
const JobTTL = 2 * time.Minute

// Job is one validated remote dispatch, as serve hands it to the helper.
type Job struct {
	// Dir is the project root the helper is bound to (cwd and runtime dir):
	// the host's clone of Repo.
	Dir  string `json:"dir"`
	Repo string `json:"repo"`
	// Mode is ModeIssue or ModeAdhoc.
	Mode   string `json:"mode"`
	Issue  int    `json:"issue,omitempty"`
	Prompt string `json:"prompt,omitempty"`
	// Spec is the ticket spec the controller's approval showed, injected
	// verbatim (dispatch.Request.TicketSpec); nil injects none.
	Spec         *ctxstore.Entry `json:"spec,omitempty"`
	Agent        string          `json:"agent,omitempty"`
	Model        string          `json:"model,omitempty"`
	Backend      string          `json:"backend,omitempty"`
	Effort       string          `json:"effort,omitempty"`
	Account      string          `json:"account,omitempty"`
	Harness      string          `json:"harness,omitempty"`
	NoWorktree   bool            `json:"no_worktree,omitempty"`
	Template     string          `json:"template,omitempty"`
	Instructions string          `json:"instructions,omitempty"`
	// Parent is the controller window the launch reports to.
	Parent windowstate.RemoteParent `json:"parent"`
}

// jobIDPattern is a job ID: 32 lowercase hex digits (NewJobID).
var jobIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ValidJobID reports whether id has the form NewJobID makes.
func ValidJobID(id string) bool { return jobIDPattern.MatchString(id) }

// JobsDir is the job dir under serveDir.
func JobsDir(serveDir string) string { return filepath.Join(serveDir, JobsDirName) }

func jobPath(serveDir, id string) string { return filepath.Join(JobsDir(serveDir), id+".json") }

// WriteJob writes j as a new job file (dir 0700, file 0600) and returns its
// ID.
func WriteJob(serveDir string, j Job) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generating job id: %w", err)
	}
	id := hex.EncodeToString(b[:])
	data, err := json.Marshal(j)
	if err != nil {
		return "", fmt.Errorf("encoding job: %w", err)
	}
	if err := safefs.WriteFile(serveDir, jobPath(serveDir, id), data, 0o600); err != nil {
		return "", fmt.Errorf("writing job: %w", err)
	}
	return id, nil
}

// RemoveJob deletes a job file; a missing one is not an error.
func RemoveJob(serveDir, id string) error {
	if !ValidJobID(id) {
		return nil
	}
	if err := os.Remove(jobPath(serveDir, id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ConsumeJob reads and removes job id from serveDir. It refuses an invalid
// ID, a job file that is a symlink, not a regular 0600 file, older than
// JobTTL at now, or not a well-formed Job. The file is removed before the
// job is returned, so a job launches at most once.
func ConsumeJob(serveDir, id string, now time.Time) (Job, error) {
	if !ValidJobID(id) {
		return Job{}, fmt.Errorf("invalid job id %q", id)
	}
	if err := safefs.CheckDir(serveDir, JobsDir(serveDir)); err != nil {
		return Job{}, fmt.Errorf("job dir: %w", err)
	}
	p := jobPath(serveDir, id)
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Job{}, errors.New("no such job: remote-dispatch-run only runs jobs agentctl serve wrote")
		}
		// A symlink (ELOOP) or other non-job: remove the entry itself.
		_ = os.Remove(p)
		return Job{}, fmt.Errorf("opening job: %w", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Job{}, fmt.Errorf("reading job: %w", err)
	}
	// Removed whatever follows: a refused job must not linger to be retried.
	if err := os.Remove(p); err != nil {
		return Job{}, fmt.Errorf("removing job: %w", err)
	}
	switch {
	case !fi.Mode().IsRegular():
		return Job{}, errors.New("job is not a regular file")
	case fi.Mode().Perm() != 0o600:
		return Job{}, fmt.Errorf("job file mode is %v, want 0600", fi.Mode().Perm())
	case now.Sub(fi.ModTime()) > JobTTL:
		return Job{}, errors.New("job is stale")
	}
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return Job{}, fmt.Errorf("reading job: %w", err)
	}
	var j Job
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&j); err != nil {
		return Job{}, fmt.Errorf("decoding job: %w", err)
	}
	if j.Dir == "" || !filepath.IsAbs(j.Dir) {
		return Job{}, errors.New("job has no absolute dir")
	}
	if j.Mode != ModeIssue && j.Mode != ModeAdhoc {
		return Job{}, fmt.Errorf("job has unknown mode %q", j.Mode)
	}
	return j, nil
}

// LaunchedPrefix starts the helper's line naming what it launched;
// ResultPrefix the `dispatch-result:` line a dispatch prints.
const (
	LaunchedPrefix = "remote-dispatch: "
	ResultPrefix   = "dispatch-result: "
)

// Launched is the helper's own answer: the host tmux session and window it
// launched in, and the window's Claude session ID ("" when the harness
// picks its own).
type Launched struct {
	HostSession string `json:"host_session"`
	WindowID    string `json:"window_id"`
	SessionID   string `json:"session_id"`
}

// WriteLaunched prints the LaunchedPrefix line.
func WriteLaunched(w io.Writer, l Launched) error {
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s%s\n", LaunchedPrefix, b)
	return err
}

// ParseOutput reads the helper's stdout: the Launched line and the raw
// dispatch-result JSON. Both are required; other lines are ignored.
func ParseOutput(out string) (Launched, json.RawMessage, error) {
	var l Launched
	var result json.RawMessage
	var haveLaunched bool
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, LaunchedPrefix):
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, LaunchedPrefix)), &l); err != nil {
				return Launched{}, nil, fmt.Errorf("parsing %q line: %w", strings.TrimSpace(LaunchedPrefix), err)
			}
			haveLaunched = true
		case strings.HasPrefix(line, ResultPrefix):
			raw := strings.TrimPrefix(line, ResultPrefix)
			if !json.Valid([]byte(raw)) {
				return Launched{}, nil, errors.New("dispatch-result line is not JSON")
			}
			result = json.RawMessage(raw)
		}
	}
	if err := sc.Err(); err != nil {
		return Launched{}, nil, err
	}
	if !haveLaunched || result == nil {
		return Launched{}, nil, errors.New("remote-dispatch-run printed no result")
	}
	return l, result, nil
}
