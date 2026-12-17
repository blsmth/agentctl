package dispatch

import (
	"testing"

	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/issueprompt"
)

// TestIssueTaskMatchesPreview pins that the task block of an issue dispatch
// is exactly the text the approval popup previews (issueprompt.Task), with
// and without a ticket spec.
func TestIssueTaskMatchesPreview(t *testing.T) {
	spec := ctxstore.Entry{Key: "ticket-o__r-427-spec", Agent: "orchestrator", Content: "Do X then Y."}
	tests := []struct {
		name  string
		specs []ctxstore.Entry
	}{
		{"no spec", nil},
		{"spec", []ctxstore.Entry{spec}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := Request{Mode: ModeDispatch, Ticket: 427, TicketTitle: "Show the issue", TicketBody: "Body\n\nmore", AgentName: "go-engineer"}
			got := taskBlock(req, modes[ModeDispatch], tt.specs)
			want := issueprompt.Task(427, "Show the issue", "Body\n\nmore", tt.specs)
			if got != want {
				t.Errorf("taskBlock =\n%q\nwant (issueprompt.Task)\n%q", got, want)
			}
		})
	}
}
