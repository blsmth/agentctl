package cleanup

import "testing"

func TestClassifyWindowAttentionFlag(t *testing.T) {
	tests := []struct {
		name string
		f    SweepFacts
		want string
	}{
		{"bare question", SweepFacts{Mode: "bare", IncludeBare: true, TurnCount: 2, Attention: "question", AttentionDetail: "Which one?"}, "asked: Which one?"},
		{"worker done", SweepFacts{Done: true, Attention: "question", AttentionDetail: "ok?"}, "asked: ok?"},
		{"improve", SweepFacts{Mode: "improve", TurnCount: 1, Attention: "errors", AttentionDetail: "3 tool failures"}, "stuck: 3 tool failures"},
		{"approval no detail", SweepFacts{Done: true, Attention: "approval"}, "missed approval"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.f.Tracked = true
			v := ClassifyWindow(tt.f)
			if v.Kind != SweepAction || v.Action != tt.want {
				t.Errorf("got %+v, want action %q", v, tt.want)
			}
		})
	}
}

func TestClassifyBareLastMessage(t *testing.T) {
	base := SweepFacts{Tracked: true, Mode: "bare", IncludeBare: true, TurnCount: 1}
	if v := ClassifyWindow(base); v.Kind != SweepClose {
		t.Fatalf("baseline = %+v, want close", v)
	}
	a := base
	a.LastMsgAsk = "pick a database"
	if v := ClassifyWindow(a); v.Kind != SweepAction || v.Action != "asked: pick a database" {
		t.Errorf("ask = %+v", v)
	}
	e := base
	e.LastMsgErr = "LLM timed out"
	if v := ClassifyWindow(e); v.Kind != SweepAction || v.Action != "could not check last message: LLM timed out" {
		t.Errorf("err = %+v", v)
	}
}
