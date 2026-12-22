// Package ctlmode is the transport-agnostic half of driving a remote tmux in
// control mode (tmux -C): a line parser for the protocol, the screen replay
// that paints a freshly attached viewer, send-keys encoding for typed bytes
// and the validated remote command line. It does no I/O: callers own the ssh
// (or test) transport.
package ctlmode

import (
	"bytes"
	"errors"
	"strings"
)

// Event is one parsed control-mode message. The concrete types below are the
// complete set; anything unrecognised arrives as Notification or Stray.
type Event interface{ isEvent() }

// Output is %output (or %extended-output) data for a pane, already unescaped.
type Output struct {
	Pane string
	Data []byte
}

// Block is a finished %begin/%end (or %error) command reply.
type Block struct {
	Time, Number, Flags string
	Lines               []string
	Error               bool
}

// Text joins the block's lines with newlines.
func (b Block) Text() string { return strings.Join(b.Lines, "\n") }

// Pause is %pause %N: the pane's output is paused.
type Pause struct{ Pane string }

// Continue is %continue %N: the pane resumed.
type Continue struct{ Pane string }

// LayoutChange is %layout-change @id layout [visible-layout [flags]].
type LayoutChange struct{ Window, Layout, VisibleLayout, Flags string }

// WindowClose is %window-close @id.
type WindowClose struct{ Window string }

// UnlinkedWindowClose is %unlinked-window-close @id.
type UnlinkedWindowClose struct{ Window string }

// WindowAdd is %window-add @id.
type WindowAdd struct{ Window string }

// SessionWindowChanged is %session-window-changed $s @id.
type SessionWindowChanged struct{ Session, Window string }

// Exit is %exit [reason].
type Exit struct{ Reason string }

// Notification is any other %name line outside a block.
type Notification struct{ Name, Args string }

// Stray is a line outside a block that does not start with %.
type Stray struct{ Line string }

func (Output) isEvent()               {}
func (Block) isEvent()                {}
func (Pause) isEvent()                {}
func (Continue) isEvent()             {}
func (LayoutChange) isEvent()         {}
func (WindowClose) isEvent()          {}
func (UnlinkedWindowClose) isEvent()  {}
func (WindowAdd) isEvent()            {}
func (SessionWindowChanged) isEvent() {}
func (Exit) isEvent()                 {}
func (Notification) isEvent()         {}
func (Stray) isEvent()                {}

// Parser turns the control-mode byte stream into Events. The zero value is
// ready. It is not safe for concurrent use.
//
// Inside a %begin block only the exact closing line (same time, number and
// flags) ends it, so command output that happens to look like %end stays
// output. %pause and %continue are the exception: tmux emits them inside the
// block of the command that triggered them, and they are reported at once.
// %output inside a block is treated as block text.
//
// What the parser holds is bounded: a line without its newline, or a %begin
// block without its %end, past Max bytes (DefaultMax when zero) stops it, and
// Err reports why. The caller should drop the connection then: a peer that
// never ends a line or a block would otherwise grow the buffer without limit.
type Parser struct {
	// Max bounds the unfinished line and the open block, in bytes.
	Max int

	buf     []byte
	inBlk   bool
	triple  string
	cur     Block
	blkSize int
	err     error
}

// DefaultMax is Parser.Max when unset: far above a capture of a large pane.
const DefaultMax = 16 << 20

// ErrTooLong is Err after the stream overran Parser.Max.
var ErrTooLong = errors.New("control mode: line or reply block too long")

// Err reports why the parser stopped (ErrTooLong), or nil.
func (p *Parser) Err() error { return p.err }

func (p *Parser) max() int {
	if p.Max > 0 {
		return p.Max
	}
	return DefaultMax
}

// Write feeds raw stream bytes, which may end mid-line, and returns the
// events completed by them. Once Err is set it returns nothing.
func (p *Parser) Write(data []byte) []Event {
	if p.err != nil {
		return nil
	}
	p.buf = append(p.buf, data...)
	var evs []Event
	for {
		i := bytes.IndexByte(p.buf, '\n')
		if i < 0 {
			break
		}
		line := p.buf[:i]
		evs = append(evs, p.Line(string(line))...)
		p.buf = p.buf[i+1:]
		if p.err != nil {
			p.buf = nil
			return evs
		}
	}
	if len(p.buf) > p.max() {
		p.err, p.buf = ErrTooLong, nil
		return evs
	}
	if len(p.buf) == 0 {
		p.buf = nil
	}
	return evs
}

// Line feeds one complete line without its newline.
func (p *Parser) Line(line string) []Event {
	if p.inBlk {
		return p.blockLine(line)
	}
	if !strings.HasPrefix(line, "%") {
		return []Event{Stray{Line: line}}
	}
	name, rest, _ := strings.Cut(line, " ")
	switch name {
	case "%begin":
		f := strings.Fields(rest)
		if len(f) != 3 {
			return []Event{Notification{Name: name, Args: rest}}
		}
		p.inBlk = true
		p.triple = strings.Join(f, " ")
		p.cur = Block{Time: f[0], Number: f[1], Flags: f[2]}
		return nil
	case "%output":
		pane, data, ok := strings.Cut(rest, " ")
		if !ok {
			return []Event{Output{Pane: pane}}
		}
		return []Event{Output{Pane: pane, Data: Unescape(data)}}
	case "%extended-output":
		pane, tail, _ := strings.Cut(rest, " ")
		_, data, ok := strings.Cut(tail, ": ")
		if !ok {
			// "%extended-output %2 0 :" with no data.
			return []Event{Output{Pane: pane}}
		}
		return []Event{Output{Pane: pane, Data: Unescape(data)}}
	case "%pause":
		return []Event{Pause{Pane: rest}}
	case "%continue":
		return []Event{Continue{Pane: rest}}
	case "%layout-change":
		f := strings.Fields(rest)
		lc := LayoutChange{}
		if len(f) > 0 {
			lc.Window = f[0]
		}
		if len(f) > 1 {
			lc.Layout = f[1]
		}
		if len(f) > 2 {
			lc.VisibleLayout = f[2]
		}
		if len(f) > 3 {
			lc.Flags = f[3]
		}
		return []Event{lc}
	case "%window-close":
		return []Event{WindowClose{Window: rest}}
	case "%unlinked-window-close":
		return []Event{UnlinkedWindowClose{Window: rest}}
	case "%window-add":
		return []Event{WindowAdd{Window: rest}}
	case "%session-window-changed":
		s, w, _ := strings.Cut(rest, " ")
		return []Event{SessionWindowChanged{Session: s, Window: w}}
	case "%exit":
		return []Event{Exit{Reason: rest}}
	}
	return []Event{Notification{Name: name, Args: rest}}
}

func (p *Parser) blockLine(line string) []Event {
	if rest, ok := strings.CutPrefix(line, "%end "); ok && rest == p.triple {
		return p.finish(false)
	}
	if rest, ok := strings.CutPrefix(line, "%error "); ok && rest == p.triple {
		return p.finish(true)
	}
	if rest, ok := strings.CutPrefix(line, "%pause "); ok && validPane(rest) {
		return []Event{Pause{Pane: rest}}
	}
	if rest, ok := strings.CutPrefix(line, "%continue "); ok && validPane(rest) {
		return []Event{Continue{Pane: rest}}
	}
	p.blkSize += len(line) + 1
	if p.blkSize > p.max() {
		p.err = ErrTooLong
		p.inBlk, p.triple, p.cur, p.blkSize = false, "", Block{}, 0
		return nil
	}
	p.cur.Lines = append(p.cur.Lines, line)
	return nil
}

func (p *Parser) finish(isErr bool) []Event {
	b := p.cur
	b.Error = isErr
	p.inBlk, p.triple, p.cur, p.blkSize = false, "", Block{}, 0
	return []Event{b}
}

// validPane reports whether s is a pane ID like "%12".
func validPane(s string) bool {
	if len(s) < 2 || s[0] != '%' {
		return false
	}
	for _, c := range s[1:] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// Unescape decodes control-mode output: a backslash followed by three octal
// digits is one byte; everything else (including raw UTF-8 and a backslash
// not followed by three octal digits) passes through.
func Unescape(s string) []byte {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && i+3 < len(s) && isOct(s[i+1]) && isOct(s[i+2]) && isOct(s[i+3]) && s[i+1] <= '3' {
			out = append(out, (s[i+1]-'0')<<6|(s[i+2]-'0')<<3|(s[i+3]-'0'))
			i += 3
			continue
		}
		out = append(out, c)
	}
	return out
}

func isOct(c byte) bool { return c >= '0' && c <= '7' }
