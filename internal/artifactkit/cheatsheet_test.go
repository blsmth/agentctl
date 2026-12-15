package artifactkit

import (
	"strings"
	"testing"
)

func TestCheatsheetCoversEveryBlockInOrder(t *testing.T) {
	sheet := Cheatsheet()
	last := -1
	for _, typ := range blockOrder {
		i := strings.Index(sheet, "\n"+typ+": ")
		if i < 0 || i < last {
			t.Fatalf("block %q missing or out of order in cheat sheet", typ)
		}
		last = i
	}
	for _, want := range []string{"chart*:line|area|bar", "shape*:briefing|story", "kind:report|dashboard|comparison|diagram (old name of shape)", "value*:sn?"} {
		if !strings.Contains(sheet, want) {
			t.Errorf("cheat sheet lacks %q", want)
		}
	}
}

func TestBlockHelp(t *testing.T) {
	got, err := BlockHelp("kpis")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"items*: array of objects", "    label*: str", "span: full|half"} {
		if !strings.Contains(got, want) {
			t.Errorf("kpis help lacks %q:\n%s", want, got)
		}
	}
	if _, err := BlockHelp("nope"); err == nil || !strings.Contains(err.Error(), "sources") {
		t.Errorf("unknown type error = %v, want the known types listed", err)
	}
}

func TestUnknownFieldListsAllowed(t *testing.T) {
	errs := Validate([]byte(`{"kind":"comparison","title":"t","blocks":[{"type":"quote","text":"x","bogus":1}],"nope":1}`))
	var got []string
	for _, e := range errs {
		got = append(got, e.String())
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{
		`blocks[0].bogus: unknown field (allowed: title, text, attribution, size, span, collapsed, tab, emphasis, break_before)`,
		`nope: unknown field (allowed: shape, kind, title, summary,`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("errors lack %q:\n%s", want, all)
		}
	}
}
