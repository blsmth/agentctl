package ctlmode

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestUnescape(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		{"plain", "bash-5.3$ ", "bash-5.3$ "},
		{"octal controls", `\015\033[K\015bash`, "\r\x1b[K\rbash"},
		{"backslash", `a\134b`, `a\b`},
		{"raw utf8", "é✓", "é✓"},
		{"short escape stays", `x\1`, `x\1`},
		{"non octal stays", `\089`, `\089`},
		{"too big first digit stays", `\477`, `\477`},
		{"trailing backslash", `a\`, `a\`},
		{"max byte", `\377`, "\xff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(Unescape(tc.in)); got != tc.want {
				t.Errorf("Unescape(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func FuzzUnescape(f *testing.F) {
	for _, s := range []string{`\015`, `\\`, `\13`, "é", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if got := Unescape(s); len(got) > len(s) {
			t.Fatalf("output longer than input: %q -> %q", s, got)
		}
	})
}

func FuzzParser(f *testing.F) {
	f.Add("%begin 1 2 0\n%end 1 2 0\n%output %1 a\\134\n")
	f.Add("%exit\n%pause %1\n")
	f.Fuzz(func(t *testing.T, s string) {
		var p Parser
		whole := p.Write([]byte(s))
		var q Parser
		var split []Event
		for i := 0; i < len(s); i++ {
			split = append(split, q.Write([]byte{s[i]})...)
		}
		if !reflect.DeepEqual(whole, split) && !(len(whole) == 0 && len(split) == 0) {
			t.Fatalf("byte-wise feeding differs: %#v vs %#v", whole, split)
		}
	})
}

func TestParser(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want []Event
	}{
		{"output", "%output %0 \\015\\033[K\\015bash-5.3$ \n",
			[]Event{Output{Pane: "%0", Data: []byte("\r\x1b[K\rbash-5.3$ ")}}},
		{"output backslash and utf8", "%output %3 a\\134b é✓\n",
			[]Event{Output{Pane: "%3", Data: []byte(`a\b é✓`)}}},
		{"output for another pane keeps its id", "%output %9 x\n",
			[]Event{Output{Pane: "%9", Data: []byte("x")}}},
		{"extended output", "%extended-output %2 0 : \\033[1mhi\n",
			[]Event{Output{Pane: "%2", Data: []byte("\x1b[1mhi")}}},
		{"extended output data with colon", "%extended-output %2 17 : a : b\n",
			[]Event{Output{Pane: "%2", Data: []byte("a : b")}}},
		{"empty output", "%output %1 \n", []Event{Output{Pane: "%1", Data: []byte{}}}},
		{"block", "%begin 1700 5 1\nline one\nline two\n%end 1700 5 1\n",
			[]Event{Block{Time: "1700", Number: "5", Flags: "1", Lines: []string{"line one", "line two"}}}},
		{"empty block", "%begin 1 2 0\n%end 1 2 0\n",
			[]Event{Block{Time: "1", Number: "2", Flags: "0"}}},
		{"error block", "%begin 1 3 1\nparse error: syntax error\n%error 1 3 1\n",
			[]Event{Block{Time: "1", Number: "3", Flags: "1", Lines: []string{"parse error: syntax error"}, Error: true}}},
		{"forged end with wrong triple stays output", "%begin 1 4 1\n%end 9 9 9\n%error 1 4 0\nreal\n%end 1 4 1\n",
			[]Event{Block{Time: "1", Number: "4", Flags: "1", Lines: []string{"%end 9 9 9", "%error 1 4 0", "real"}}}},
		{"pause inside block", "%begin 1 6 1\n%pause %11\nscreen row\n%end 1 6 1\n%continue %11\n",
			[]Event{Pause{Pane: "%11"}, Block{Time: "1", Number: "6", Flags: "1", Lines: []string{"screen row"}}, Continue{Pane: "%11"}}},
		{"pause lookalike inside block is text", "%begin 1 6 1\n%pause now\n%end 1 6 1\n",
			[]Event{Block{Time: "1", Number: "6", Flags: "1", Lines: []string{"%pause now"}}}},
		{"output inside block is text", "%begin 1 7 1\n%output %1 x\n%end 1 7 1\n",
			[]Event{Block{Time: "1", Number: "7", Flags: "1", Lines: []string{"%output %1 x"}}}},
		{"pause outside block", "%pause %4\n", []Event{Pause{Pane: "%4"}}},
		{"layout", "%layout-change @16 bb62,80x24,0,0,5 bb62,80x24,0,0,5 *\n",
			[]Event{LayoutChange{Window: "@16", Layout: "bb62,80x24,0,0,5", VisibleLayout: "bb62,80x24,0,0,5", Flags: "*"}}},
		{"window events", "%window-add @0\n%window-close @1\n%unlinked-window-close @11\n%session-window-changed $0 @16\n",
			[]Event{WindowAdd{Window: "@0"}, WindowClose{Window: "@1"}, UnlinkedWindowClose{Window: "@11"}, SessionWindowChanged{Session: "$0", Window: "@16"}}},
		{"unknown notification", "%sessions-changed\n", []Event{Notification{Name: "%sessions-changed"}}},
		{"exit bare", "%exit\n", []Event{Exit{}}},
		{"exit reason", "%exit server exited unexpectedly\n", []Event{Exit{Reason: "server exited unexpectedly"}}},
		{"stray line", "hello\n", []Event{Stray{Line: "hello"}}},
		{"malformed begin", "%begin 1 2\n", []Event{Notification{Name: "%begin", Args: "1 2"}}},
		{"partial line waits", "%output %1 ab", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p Parser
			got := p.Write([]byte(tc.in))
			if len(got) == 0 && len(tc.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got  %#v\nwant %#v", got, tc.want)
			}
		})
	}
}

func TestParserPartialWrites(t *testing.T) {
	var p Parser
	var got []Event
	for _, chunk := range []string{"%out", "put %1 he", "llo\n%begin 1 2 1\nx\n%en", "d 1 2 1\n%exit\n"} {
		got = append(got, p.Write([]byte(chunk))...)
	}
	want := []Event{
		Output{Pane: "%1", Data: []byte("hello")},
		Block{Time: "1", Number: "2", Flags: "1", Lines: []string{"x"}},
		Exit{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v want %#v", got, want)
	}
}

func TestParserResyncTranscript(t *testing.T) {
	// The prototype's resync reply: %pause arrives inside the first block.
	in := "%begin 1 10 1\n%pause %11\n\x1b[1mrow\x1b[0m\n%end 1 10 1\n" +
		"%begin 1 11 1\n0 4 100 30 0 1\n%end 1 11 1\n%continue %11\n%output %11 new\n"
	var p Parser
	got := p.Write([]byte(in))
	if len(got) != 5 {
		t.Fatalf("got %d events: %#v", len(got), got)
	}
	if _, ok := got[0].(Pause); !ok {
		t.Errorf("first event %#v, want Pause", got[0])
	}
	if b := got[1].(Block); b.Text() != "\x1b[1mrow\x1b[0m" {
		t.Errorf("capture block text %q", b.Text())
	}
}

func TestIsSplitLayoutAndSize(t *testing.T) {
	for _, tc := range []struct {
		layout string
		split  bool
		w, h   int
		ok     bool
	}{
		{"bb62,80x24,0,0,5", false, 80, 24, true},
		{"9c5d,120x40,0,0{60x40,0,0,1,59x40,61,0,2}", true, 120, 40, true},
		{"a1b2,80x24,0,0[80x12,0,0,1,80x11,0,13,2]", true, 80, 24, true},
		{"garbage", false, 0, 0, false},
		{"x,axb,1", false, 0, 0, false},
	} {
		if got := IsSplitLayout(tc.layout); got != tc.split {
			t.Errorf("IsSplitLayout(%q) = %v", tc.layout, got)
		}
		w, h, ok := LayoutSize(tc.layout)
		if w != tc.w || h != tc.h || ok != tc.ok {
			t.Errorf("LayoutSize(%q) = %d,%d,%v", tc.layout, w, h, ok)
		}
	}
}

func TestParseState(t *testing.T) {
	s, err := ParseState("1 2 5 100 24 0 0 1 0 1 1 1 1 1 0 0 23")
	if err != nil {
		t.Fatal(err)
	}
	want := State{AltScreen: true, CursorX: 2, CursorY: 5, Width: 100, Height: 24, AppKeypad: true, Wrap: true,
		MouseStandard: true, MouseButton: true, MouseAll: true, MouseSGR: true, ScrollTop: 0, ScrollBottom: 23}
	if s != want {
		t.Errorf("got %+v want %+v", s, want)
	}
	for _, bad := range []string{"", "1 2 3", "a 2 5 100 24 0 0 1 0 1 1 1 1 1 0 0 23"} {
		if _, err := ParseState(bad); err == nil {
			t.Errorf("ParseState(%q) succeeded", bad)
		}
	}
	if n := len(strings.Fields(StateFormat)); n != 17 {
		t.Errorf("StateFormat has %d fields, ParseState reads 17", n)
	}
}

// TestReplayGolden pins the bytes for the real Claude window @3 seen on
// foxden: alternate screen, cursor hidden, mouse any/all with SGR reports,
// scroll region 0-23.
func TestReplayGolden(t *testing.T) {
	s := State{AltScreen: true, CursorX: 2, CursorY: 5, Width: 100, Height: 24, Wrap: true,
		MouseStandard: true, MouseButton: true, MouseAll: true, MouseSGR: true, ScrollTop: 0, ScrollBottom: 23}
	capture := "\x1b[1mhi\x1b[0m\n\n  x\n\n"
	want := "\x1b[?1049h" +
		"\x1b[0m\x1b[r\x1b[4l\x1b[?7h\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1005l\x1b[?1006l" +
		"\x1b[H\x1b[2J" +
		"\x1b[1;1H\x1b[1mhi\x1b[0m\x1b[0m" +
		"\x1b[3;1H  x\x1b[0m" +
		"\x1b[?1l\x1b>\x1b[?1003h\x1b[?1006h\x1b[?7h\x1b[4l\x1b[6;3H\x1b[?25l"
	if got := string(Replay([]byte(capture), s)); got != want {
		t.Errorf("Replay:\n got %q\nwant %q", got, want)
	}
}

func TestReplayModes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		s       State
		capture string
		want    []string
		not     []string
	}{
		{"main screen", State{Width: 80, Height: 24, Wrap: true, CursorVisible: true, ScrollBottom: 23},
			"a\n", []string{"\x1b[?1049l", "\x1b[?25h", "\x1b[1;1H"}, []string{"\x1b[?1049h", "\x1b[?1003h", "\x1b[?1006h"}},
		{"app cursor and keypad", State{AppCursorKeys: true, AppKeypad: true, Height: 24, ScrollBottom: 23},
			"", []string{"\x1b[?1h", "\x1b="}, nil},
		{"button mouse with utf8", State{MouseStandard: true, MouseButton: true, MouseUTF8: true, Height: 24, ScrollBottom: 23},
			"", []string{"\x1b[?1002h", "\x1b[?1005h"}, []string{"\x1b[?1003h", "\x1b[?1006h"}},
		{"standard mouse", State{MouseStandard: true, Height: 24, ScrollBottom: 23},
			"", []string{"\x1b[?1000h"}, []string{"\x1b[?1002h"}},
		{"scroll region", State{Height: 24, ScrollTop: 2, ScrollBottom: 20},
			"", []string{"\x1b[3;21r"}, nil},
		{"insert and no wrap", State{Insert: true, Height: 24, ScrollBottom: 23},
			"", []string{"\x1b[4h", "\x1b[?7l"}, nil},
		{"capture longer than pane is clipped", State{Height: 2, ScrollBottom: 1},
			"a\nb\nc\nd\n", []string{"\x1b[2;1Hb"}, []string{"\x1b[3;1H"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := string(Replay([]byte(tc.capture), tc.s))
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("missing %q in %q", w, got)
				}
			}
			for _, n := range tc.not {
				if strings.Contains(got, n) {
					t.Errorf("unexpected %q in %q", n, got)
				}
			}
		})
	}
}

func TestEncodeKeys(t *testing.T) {
	got := EncodeKeys([]byte("\x1b[A\xc3\xa9\xe2\x9c\x93\t\r\x00"))
	want := []string{"send-keys -H 1b 5b 41 c3 a9 e2 9c 93 09 0d 00"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
	if EncodeKeys(nil) != nil {
		t.Error("empty input must give no commands")
	}

	cmds, err := EncodeKeysTo("%11", []byte("é"))
	if err != nil || len(cmds) != 1 || cmds[0] != "send-keys -t %11 -H c3 a9" {
		t.Errorf("EncodeKeysTo = %q, %v", cmds, err)
	}
	for _, bad := range []string{"", "11", "%1;x", "%a", "-t"} {
		if _, err := EncodeKeysTo(bad, []byte("x")); err == nil {
			t.Errorf("EncodeKeysTo(%q) accepted", bad)
		}
	}
}

func TestEncodeKeysChunks(t *testing.T) {
	in := bytes.Repeat([]byte{0xab}, 5000)
	for _, pane := range []string{"", "%99999999"} {
		var cmds []string
		if pane == "" {
			cmds = EncodeKeys(in)
		} else {
			var err error
			if cmds, err = EncodeKeysTo(pane, in); err != nil {
				t.Fatal(err)
			}
		}
		total := 0
		for _, c := range cmds {
			if len(c) > MaxCommandLen {
				t.Errorf("command of %d bytes exceeds %d", len(c), MaxCommandLen)
			}
			total += strings.Count(c, " ab")
		}
		if total != len(in) {
			t.Errorf("pane %q: encoded %d of %d bytes", pane, total, len(in))
		}
	}
}

func TestRemoteCommand(t *testing.T) {
	got, err := RemoteCommand("agentctl-proj", "agentctl-mobileview-ssh-abcd1234-deadbeef", "@3")
	if err != nil {
		t.Fatal(err)
	}
	want := `exec tmux -u -C new-session -f pause-after=2 -t '=agentctl-proj' -s 'agentctl-mobileview-ssh-abcd1234-deadbeef'` +
		` \; set-option -t '=agentctl-mobileview-ssh-abcd1234-deadbeef:' destroy-unattached on` +
		` \; select-window -t '=agentctl-mobileview-ssh-abcd1234-deadbeef:@3'`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}

	for _, tc := range []struct{ name, home, viewer, win string }{
		{"semicolon home", "a;b", "v", "@1"},
		{"dash home", "-x", "v", "@1"},
		{"dash viewer", "h", "-x", "@1"},
		{"space window", "h", "v", "@1 2"},
		{"window without at", "h", "v", "1"},
		{"window injection", "h", "v", "@1;kill-server"},
		{"empty home", "", "v", "@1"},
		{"empty viewer", "h", "", "@1"},
		{"quote in home", "h'x", "v", "@1"},
		{"colon in viewer", "h", "v:1", "@1"},
		{"newline", "h\nx", "v", "@1"},
		{"dollar", "$(id)", "v", "@1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if cmd, err := RemoteCommand(tc.home, tc.viewer, tc.win); err == nil {
				t.Errorf("accepted: %s", cmd)
			}
		})
	}
}

func TestControlCommands(t *testing.T) {
	if got, err := ResyncCommand("%11"); err != nil || !strings.HasPrefix(got, `refresh-client -A '%11:pause' ; capture-pane -p -e -t '%11' ; display -p -t '%11' '`) ||
		!strings.HasSuffix(got, `; refresh-client -A '%11:continue'`) {
		t.Errorf("ResyncCommand = %q, %v", got, err)
	}
	if _, err := ResyncCommand("%1;x"); err == nil {
		t.Error("ResyncCommand accepted a bad pane")
	}
	if got, err := ResizeCommand("@11", 91, 26); err != nil || got != "resize-window -t @11 -x 91 -y 26" {
		t.Errorf("ResizeCommand = %q, %v", got, err)
	}
	for _, bad := range [][3]any{{"@1 2", 80, 24}, {"@1", 0, 24}, {"@1", 80, -1}, {"@1", 99999, 24}} {
		if _, err := ResizeCommand(bad[0].(string), bad[1].(int), bad[2].(int)); err == nil {
			t.Errorf("ResizeCommand%v accepted", bad)
		}
	}
	if got, err := UnsetSizeCommand("@11"); err != nil || got != "set-option -w -u -t @11 window-size" {
		t.Errorf("UnsetSizeCommand = %q, %v", got, err)
	}
	if _, err := UnsetSizeCommand("11"); err == nil {
		t.Error("UnsetSizeCommand accepted a bad window")
	}
}

func TestRemoteCommandSocket(t *testing.T) {
	got, err := RemoteCommandSocket("agentctl-test", "agentctl-t", "v", "@1")
	if err != nil || !strings.HasPrefix(got, "exec tmux -L 'agentctl-test' -u -C new-session ") {
		t.Errorf("RemoteCommandSocket = %q, %v", got, err)
	}
	for _, bad := range []string{"-x", "a b", "a;b", "a'b"} {
		if _, err := RemoteCommandSocket(bad, "h", "v", "@1"); err == nil {
			t.Errorf("socket %q accepted", bad)
		}
	}
}

func TestBatch(t *testing.T) {
	cmds, err := EncodeKeysTo("%5", bytes.Repeat([]byte{'x'}, 20000))
	if err != nil {
		t.Fatal(err)
	}
	groups := Batch(cmds)
	if len(groups) >= len(cmds) || len(groups) < 2 {
		t.Fatalf("%d commands in %d lines", len(cmds), len(groups))
	}
	n := 0
	for _, g := range groups {
		line := JoinLine(g)
		if len(line) > MaxLineLen {
			t.Errorf("line of %d bytes exceeds %d", len(line), MaxLineLen)
		}
		if got := strings.Count(line, " ; ") + 1; got != len(g) {
			t.Errorf("line has %d commands, group %d", got, len(g))
		}
		n += len(g)
	}
	if n != len(cmds) {
		t.Errorf("batched %d of %d commands", n, len(cmds))
	}
	if Batch(nil) != nil {
		t.Error("no commands must give no lines")
	}
	long := strings.Repeat("a", MaxLineLen+5)
	if g := Batch([]string{"x", long, "y"}); len(g) != 3 || g[1][0] != long {
		t.Errorf("an over-long command must get its own line: %d groups", len(g))
	}
}

func TestParserBounded(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
	}{
		{"line without newline", strings.Repeat("x", 300)},
		{"unterminated block", "%begin 1 2 1\n" + strings.Repeat("row\n", 100)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Parser{Max: 256}
			p.Write([]byte(tc.in))
			if !errors.Is(p.Err(), ErrTooLong) {
				t.Fatalf("Err = %v", p.Err())
			}
			if evs := p.Write([]byte("%exit\n")); evs != nil {
				t.Errorf("a stopped parser returned %v", evs)
			}
		})
	}
	// Blocks that end under the cap are fine: the count restarts per block.
	p := Parser{Max: 256}
	for range 10 {
		p.Write([]byte("%begin 1 2 1\n" + strings.Repeat("row\n", 40) + "%end 1 2 1\n"))
	}
	if p.Err() != nil {
		t.Errorf("Err = %v after blocks under the cap", p.Err())
	}
}
