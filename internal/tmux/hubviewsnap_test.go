package tmux

import "testing"

func TestSnapshotViewerState(t *testing.T) {
	const v = ViewerSessionPrefix
	sessions := "proj\tg1\t@1\t\n" + v + "\tg1\t@7\t@7/99\nother\t\t@3\t\n"
	tests := []struct {
		name, sessions, clients string
		want                    ViewerState
	}{
		{"no viewer", "proj\tg1\t@1\t", "proj", ViewerState{}},
		{"viewer with client", sessions, v + "\n", ViewerState{Viewer: v, Home: "proj", Window: "@7", Intent: "@7", IntentToken: "@7/99", Viewed: "@7"}},
		{"viewer without client", sessions, "", ViewerState{Viewer: v, Home: "proj", Window: "@7", Intent: "@7", IntentToken: "@7/99"}},
		{"home has direct client", sessions, v + "\nproj\n", ViewerState{Viewer: v, Home: "proj", Window: "@7", Intent: "@7", IntentToken: "@7/99"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := snapshotViewerState(tt.sessions, tt.clients); got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestHubViewerSnapshotTwoReads(t *testing.T) {
	old := hubSnapRun
	t.Cleanup(func() { hubSnapRun = old })
	var calls [][]string
	hubSnapRun = func(args ...string) (string, error) {
		calls = append(calls, args)
		return "", nil
	}
	_ = HubViewerSnapshot()
	if len(calls) != 2 {
		t.Errorf("tmux reads = %d, want 2: %v", len(calls), calls)
	}
}
