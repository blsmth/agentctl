package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/agentlint"
)

func TestWriteAgentsLint(t *testing.T) {
	fs := []agentlint.Finding{
		{Severity: agentlint.Error, Agent: "a", File: "/x/a.md", Message: "bad"},
		{Severity: agentlint.Warning, Agent: "b", File: "/x/b.md", Message: "meh"},
	}
	var buf bytes.Buffer
	errs, err := writeAgentsLint(&buf, fs, false)
	if err != nil || errs != 1 {
		t.Fatalf("errs=%d err=%v", errs, err)
	}
	want := "error a /x/a.md: bad\nwarning b /x/b.md: meh\n1 errors, 1 warnings\n"
	if buf.String() != want {
		t.Errorf("text = %q", buf.String())
	}

	buf.Reset()
	if _, err := writeAgentsLint(&buf, nil, true); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Findings []agentlint.Finding
		Errors   int
	}
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil || got.Findings == nil || got.Errors != 0 {
		t.Errorf("json = %s (%v)", buf.String(), err)
	}
	if !strings.Contains(buf.String(), `"findings": []`) {
		t.Errorf("empty findings should encode as []: %s", buf.String())
	}
}
