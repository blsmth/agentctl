package windowstate

import "testing"

func TestMarkSessionStarted(t *testing.T) {
	failedAttention := func() *Attention { return &Attention{Reason: AttentionErrors, Detail: "launch failed: boom"} }
	tests := []struct {
		name          string
		ws            WindowState
		wantCleared   bool
		wantAttention bool
	}{
		{name: "pending", ws: WindowState{Launch: LaunchPending}},
		{name: "trust prompt", ws: WindowState{Launch: LaunchTrustPrompt}},
		{
			name:        "failed launch clears its attention",
			ws:          WindowState{Launch: LaunchFailed, LaunchError: "boom", Attention: failedAttention()},
			wantCleared: true,
		},
		{
			name:          "another attention is kept",
			ws:            WindowState{Launch: LaunchPending, Attention: &Attention{Reason: AttentionQuestion}},
			wantAttention: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ws := tt.ws
			if got := MarkSessionStarted(&ws); got != tt.wantCleared {
				t.Errorf("cleared = %v, want %v", got, tt.wantCleared)
			}
			if ws.Launch != LaunchStarted || ws.LaunchError != "" {
				t.Errorf("launch=%q error=%q", ws.Launch, ws.LaunchError)
			}
			if (ws.Attention != nil) != tt.wantAttention {
				t.Errorf("attention = %+v", ws.Attention)
			}
		})
	}
}
