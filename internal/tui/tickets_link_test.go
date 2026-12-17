package tui

import (
	"encoding/json"
	"testing"
)

func TestLinkPRsToIssues(t *testing.T) {
	const raw = `[
		{"number":40,"headRefName":"feature/backend-12","closingIssuesReferences":[{"number":12}]},
		{"number":41,"headRefName":"agent/go-engineer/issue-7"},
		{"number":42,"headRefName":"fix/PODS-4558-opensearch"},
		{"number":43,"headRefName":"agent/go-engineer/issue-9"},
		{"number":44,"headRefName":"fix/other","closingIssuesReferences":[{"number":9,"url":"https://github.com/o/r/issues/9"}]},
		{"number":45,"headRefName":"fix/cross-repo","closingIssuesReferences":[{"number":5,"url":"https://github.com/other/repo/issues/5"}]}
	]`
	var prs []ghPR
	if err := json.Unmarshal([]byte(raw), &prs); err != nil {
		t.Fatal(err)
	}
	got := linkPRsToIssues(prs, "o/r")
	want := map[int]int{12: 40, 7: 41, 9: 44}
	if len(got) != len(want) {
		t.Errorf("linked %d issues, want %d: %+v", len(got), len(want), got)
	}
	for issue, pr := range want {
		if got[issue].Number != pr {
			t.Errorf("issue #%d -> PR #%d, want #%d", issue, got[issue].Number, pr)
		}
	}
}
