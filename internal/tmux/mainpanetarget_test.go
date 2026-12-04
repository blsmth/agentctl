package tmux

import (
	"reflect"
	"testing"
)

func TestFirstPanePerWindow(t *testing.T) {
	tests := []struct {
		name, out string
		want      []string
	}{
		{"empty", "", nil},
		{"one pane each", "@1\t/a\tx\n@2\t/b\ty\n", []string{"@1\t/a\tx", "@2\t/b\ty"}},
		{
			// A shell split off the agent and cd'd elsewhere is a later pane
			// of the same window: the agent pane's path wins.
			"split window keeps first pane",
			"@1\t/wt\tagent\n@1\t/tmp\tagent\n@1\t/wt\tagent\n@2\t/b\tshell\n",
			[]string{"@1\t/wt\tagent", "@2\t/b\tshell"},
		},
		{"blank lines dropped", "\n@1\t/a\n\n@2\t/b\n", []string{"@1\t/a", "@2\t/b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := firstPanePerWindow(tt.out); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("firstPanePerWindow = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHasExtraPanes(t *testing.T) {
	tests := []struct {
		name, out, main, chrome, hud string
		want                         bool
	}{
		{"main and chrome", "%1\n%2\n", "%1", "%2", "", false},
		{"main chrome hud", "%1\n%3\n%2\n", "%1", "%2", "%3", false},
		{"split right of main", "%1\n%4\n%2\n", "%1", "%2", "", true},
		{"split below main", "%1\n%4\n%5\n%2\n", "%1", "%2", "", true},
		{"empty", "", "%1", "%2", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasExtraPanes(tt.out, tt.main, tt.chrome, tt.hud); got != tt.want {
				t.Errorf("hasExtraPanes = %v, want %v", got, tt.want)
			}
		})
	}
}
