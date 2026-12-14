package artifactkit

import "testing"

func TestStyleOf(t *testing.T) {
	tests := []struct{ name, spec, shape, style string }{
		{"declared", `{"shape":"story","theme":{"style":"poster"}}`, "story", "poster"},
		{"kind alias", `{"kind":"dashboard"}`, "board", "quiet"},
		{"theme without style", `{"shape":"board","theme":{"accent":"teal"}}`, "board", "quiet"},
		{"shape wins over kind", `{"shape":"briefing","kind":"report","theme":{"style":"memo"}}`, "briefing", "memo"},
		{"garbage", `[1]`, "", "quiet"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			shape, style := StyleOf([]byte(tc.spec))
			if shape != tc.shape || style != tc.style {
				t.Errorf("StyleOf = %q, %q; want %q, %q", shape, style, tc.shape, tc.style)
			}
		})
	}
}
