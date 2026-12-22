package ctlmode

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

// StateFormat is the tmux format for one `display -p -t %pane` call that
// yields everything Replay needs beyond the captured text. Fields are space
// separated integers, in the order ParseState reads them.
const StateFormat = "#{alternate_on} #{cursor_x} #{cursor_y} #{pane_width} #{pane_height}" +
	" #{cursor_flag} #{keypad_cursor_flag} #{keypad_flag} #{insert_flag} #{wrap_flag}" +
	" #{mouse_standard_flag} #{mouse_button_flag} #{mouse_all_flag} #{mouse_sgr_flag} #{mouse_utf8_flag}" +
	" #{scroll_region_upper} #{scroll_region_lower}"

// State is the terminal mode state of a pane that capture-pane does not carry.
// Cursor and scroll-region values are 0-based, as tmux reports them.
type State struct {
	AltScreen     bool
	CursorX       int
	CursorY       int
	Width, Height int
	CursorVisible bool
	AppCursorKeys bool // DECCKM
	AppKeypad     bool
	Insert        bool
	Wrap          bool
	MouseStandard bool // ?1000
	MouseButton   bool // ?1002
	MouseAll      bool // ?1003
	MouseSGR      bool // ?1006
	MouseUTF8     bool // ?1005
	ScrollTop     int
	ScrollBottom  int
}

// ParseState parses the output of `display -p` with StateFormat.
func ParseState(line string) (State, error) {
	f := strings.Fields(line)
	const n = 17
	if len(f) != n {
		return State{}, fmt.Errorf("state: want %d fields, got %d in %q", n, len(f), line)
	}
	v := make([]int, n)
	for i, s := range f {
		x, err := strconv.Atoi(s)
		if err != nil {
			return State{}, fmt.Errorf("state: field %d %q: %w", i, s, err)
		}
		v[i] = x
	}
	return State{
		AltScreen: v[0] != 0, CursorX: v[1], CursorY: v[2], Width: v[3], Height: v[4],
		CursorVisible: v[5] != 0, AppCursorKeys: v[6] != 0, AppKeypad: v[7] != 0,
		Insert: v[8] != 0, Wrap: v[9] != 0,
		MouseStandard: v[10] != 0, MouseButton: v[11] != 0, MouseAll: v[12] != 0,
		MouseSGR: v[13] != 0, MouseUTF8: v[14] != 0,
		ScrollTop: v[15], ScrollBottom: v[16],
	}, nil
}

// Replay returns the bytes that paint a viewer terminal to match a pane:
// capture is the `capture-pane -p -e` text (no -J: rows are placed by
// position), s the pane's modes. The sequence selects the screen buffer,
// clears it, draws each row at its position, then sets scroll region, modes
// and finally the cursor, so the following live output continues correctly.
//
// Two modes cannot be restored exactly. Of the mouse tracking modes only the
// highest one set is replayed (?1003 over ?1002 over ?1000): a terminal keeps
// one active anyway. Bracketed paste is not replayed at all, since no tmux
// format exposes it: a pasted block reaches the remote app without the
// paste markers until it sets the mode again.
func Replay(capture []byte, s State) []byte {
	var b bytes.Buffer
	if s.AltScreen {
		b.WriteString("\x1b[?1049h")
	} else {
		b.WriteString("\x1b[?1049l")
	}
	// Known baseline: attributes off, full-screen scroll region, no insert,
	// wrap on, mouse modes off, clear.
	b.WriteString("\x1b[0m\x1b[r\x1b[4l\x1b[?7h\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1005l\x1b[?1006l")
	b.WriteString("\x1b[H\x1b[2J")

	rows := strings.Split(strings.TrimRight(string(capture), "\n"), "\n")
	if s.Height > 0 && len(rows) > s.Height {
		rows = rows[:s.Height]
	}
	for i, row := range rows {
		row = strings.TrimSuffix(row, "\r")
		if row == "" {
			continue
		}
		fmt.Fprintf(&b, "\x1b[%d;1H%s\x1b[0m", i+1, row)
	}

	if s.ScrollBottom > s.ScrollTop && (s.ScrollTop > 0 || (s.Height > 0 && s.ScrollBottom < s.Height-1)) {
		fmt.Fprintf(&b, "\x1b[%d;%dr", s.ScrollTop+1, s.ScrollBottom+1)
	}
	b.WriteString(flag(s.AppCursorKeys, "\x1b[?1h", "\x1b[?1l"))
	b.WriteString(flag(s.AppKeypad, "\x1b=", "\x1b>"))
	switch {
	case s.MouseAll:
		b.WriteString("\x1b[?1003h")
	case s.MouseButton:
		b.WriteString("\x1b[?1002h")
	case s.MouseStandard:
		b.WriteString("\x1b[?1000h")
	}
	if s.MouseSGR {
		b.WriteString("\x1b[?1006h")
	} else if s.MouseUTF8 {
		b.WriteString("\x1b[?1005h")
	}
	b.WriteString(flag(s.Wrap, "\x1b[?7h", "\x1b[?7l"))
	b.WriteString(flag(s.Insert, "\x1b[4h", "\x1b[4l"))
	fmt.Fprintf(&b, "\x1b[%d;%dH", max(s.CursorY, 0)+1, max(s.CursorX, 0)+1)
	b.WriteString(flag(s.CursorVisible, "\x1b[?25h", "\x1b[?25l"))
	return b.Bytes()
}

func flag(on bool, yes, no string) string {
	if on {
		return yes
	}
	return no
}
