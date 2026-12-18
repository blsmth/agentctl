package hooks

import "testing"

// kongBool accepts exactly what Kong v1's boolMapper accepts.
func TestKongBool(t *testing.T) {
	tests := []struct {
		in       string
		want, ok bool
	}{
		{"true", true, true}, {"TRUE", true, true}, {"True", true, true},
		{"1", true, true}, {"yes", true, true}, {"YES", true, true},
		{"false", false, true}, {"False", false, true}, {"0", false, true},
		{"no", false, true}, {"NO", false, true},
		{"t", false, false}, {"T", false, false}, {"f", false, false}, {"F", false, false},
		{"", false, false}, {"maybe", false, false}, {"y", false, false}, {"2", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, ok := kongBool(tt.in)
			if got != tt.want || ok != tt.ok {
				t.Errorf("kongBool(%q) = %v, %v; want %v, %v", tt.in, got, ok, tt.want, tt.ok)
			}
		})
	}
}
