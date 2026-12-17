package sessionlog

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readFixture(t *testing.T, name string, o Options) []Event {
	t.Helper()
	evs, err := Read(filepath.Join("testdata", name), o)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func TestParseClaude(t *testing.T) {
	evs := readFixture(t, "claude.jsonl", Options{MarkRunning: true})
	var got []string
	for _, e := range evs {
		got = append(got, fmt.Sprintf("%s|%s", e.Kind, e.Summary))
	}
	joined := strings.Join(got, "\n")
	for _, bad := range []string{"secret-reminder-body", "hidden thought", "sidechain", "Caveat", "huge summary", "uds:", "\x1b"} {
		if strings.Contains(joined, bad) {
			t.Errorf("output leaks %q:\n%s", bad, joined)
		}
	}
	want := []string{
		"user|Fix the flaky test in internal/foo.",
		"tool|Read  /repo/internal/foo/foo_test.go",
		"tool|Bash  Run the foo tests five times",
		"error|FAIL TestFoo: token=hunter2",
		"msg|from agent-go-engineer-adhoc-6f9f0565: Please also check the race detector.",
		"msg|from agent-reviewer-1: idle (PR: https://github.com/x/y/pull/1)",
		"tool|SendMessage  brandon",
		"tool|Agent  Explore: Find callers",
		"note|(context compacted)",
		"tool|Grep  flaky",
	}
	var filtered []string
	for _, g := range got {
		if !strings.HasPrefix(g, "text|") {
			filtered = append(filtered, g)
		}
	}
	if strings.Join(filtered, "\n") != strings.Join(want, "\n") {
		t.Errorf("events:\n%s\nwant:\n%s", strings.Join(filtered, "\n"), strings.Join(want, "\n"))
	}
	last := evs[len(evs)-1]
	if !last.Running || last.Tool != "Grep" {
		t.Errorf("last = %+v, want a running Grep", last)
	}
	for _, e := range evs[:len(evs)-1] {
		if e.Running {
			t.Errorf("only the last call is running: %+v", e)
		}
	}
	for _, e := range evs {
		if e.Kind == KindText && len([]rune(e.Summary)) > TextWidth {
			t.Errorf("text summary not capped: %d runes", len([]rune(e.Summary)))
		}
	}
}

func TestMarkRunningOff(t *testing.T) {
	for _, e := range readFixture(t, "claude.jsonl", Options{}) {
		if e.Running {
			t.Errorf("closed session marked running: %+v", e)
		}
	}
}

func TestErrorsOnly(t *testing.T) {
	evs := readFixture(t, "claude.jsonl", Options{ErrorsOnly: true})
	if len(evs) != 2 || evs[0].Kind != KindTool || !evs[0].IsError || evs[0].Tool != "Bash" || evs[1].Kind != KindError {
		t.Errorf("got %+v", evs)
	}
}

func TestLastAndSince(t *testing.T) {
	if evs := readFixture(t, "claude.jsonl", Options{Last: 3}); len(evs) != 3 || evs[2].Tool != "Grep" {
		t.Errorf("last 3 = %+v", evs)
	}
	now := time.Date(2026, 12, 17, 10, 0, 20, 0, time.UTC)
	evs := readFixture(t, "claude.jsonl", Options{Since: 8 * time.Second, Now: now})
	if len(evs) != 4 { // cutoff 10:00:12: SendMessage + Agent, note, Grep
		t.Errorf("since 8s = %d events: %+v", len(evs), evs)
	}
}

func TestParsePi(t *testing.T) {
	evs := readFixture(t, "pi-session.jsonl", Options{})
	kinds := map[string]int{}
	for _, e := range evs {
		kinds[e.Kind]++
	}
	if kinds[KindTool] == 0 || kinds[KindError] == 0 || kinds[KindUser] == 0 {
		t.Errorf("pi kinds = %v, want tools, an error and a user prompt", kinds)
	}
}

func TestSanitizedAndOneLine(t *testing.T) {
	for _, e := range readFixture(t, "claude.jsonl", Options{Last: 100}) {
		if strings.ContainsAny(e.Summary, "\n\x1b") {
			t.Errorf("summary not one clean line: %q", e.Summary)
		}
	}
}

// countingReaderAt records the lowest offset read.
type countingReaderAt struct {
	b      []byte
	minOff int64
	read   int64
}

func (c *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	c.minOff = min(c.minOff, off)
	n := copy(p, c.b[off:])
	c.read += int64(n)
	return n, nil
}

func TestReadTailDoesNotReadWholeFile(t *testing.T) {
	var sb strings.Builder
	line := `{"type":"assistant","timestamp":"2026-12-17T10:00:00.000Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t%d","name":"Bash","input":{"description":"step %d %s"}}]}}` + "\n"
	pad := strings.Repeat("x", 500)
	for i := range 40000 { // ~22MB
		fmt.Fprintf(&sb, line, i, i, pad)
	}
	b := []byte(sb.String())
	r := &countingReaderAt{b: b, minOff: int64(len(b))}
	evs, err := ReadTail(r, int64(len(b)), Options{Last: 40})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 40 || !strings.Contains(evs[39].Summary, "step 39999") || !strings.Contains(evs[0].Summary, "step 39960") {
		t.Fatalf("got %d events, first %q last %q", len(evs), evs[0].Summary, evs[len(evs)-1].Summary)
	}
	if r.minOff == 0 || r.read > int64(len(b))/10 {
		t.Errorf("read from offset %d, %d of %d bytes: tail read should not touch the whole file", r.minOff, r.read, len(b))
	}
}

func TestReadTailWidensAndSkipsPartialLine(t *testing.T) {
	var buf bytes.Buffer
	for i := range 5 { // fewer events than asked: must read it all, from offset 0
		fmt.Fprintf(&buf, `{"type":"user","timestamp":"2026-12-17T10:00:0%d.000Z","message":{"role":"user","content":"p%d"}}`+"\n", i, i)
	}
	buf.WriteString("{not json\n")
	r := &countingReaderAt{b: buf.Bytes()}
	r.minOff = int64(buf.Len())
	evs, err := ReadTail(r, int64(buf.Len()), Options{Last: 40})
	if err != nil || len(evs) != 5 || r.minOff != 0 {
		t.Errorf("evs=%d minOff=%d err=%v", len(evs), r.minOff, err)
	}
}

func TestReadMissing(t *testing.T) {
	if _, err := Read(filepath.Join(t.TempDir(), "nope.jsonl"), Options{}); !os.IsNotExist(unwrap(err)) {
		t.Errorf("err = %v", err)
	}
}

func unwrap(err error) error {
	for {
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return err
		}
		err = u.Unwrap()
	}
}
