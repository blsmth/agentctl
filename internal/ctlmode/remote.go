package ctlmode

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	sessionName = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]*$`)
	windowIDRe  = regexp.MustCompile(`^@[0-9]+$`)
)

func validWindowID(s string) bool { return windowIDRe.MatchString(s) }

// RemoteCommand builds the shell command line the ssh transport runs on the
// host: a control-mode client in a new session grouped with home, named
// viewer, destroyed when the client goes away, showing window windowID. Every
// value is validated and quoted; an invalid one is an error, never passed on.
func RemoteCommand(home, viewer, windowID string) (string, error) {
	return RemoteCommandSocket("", home, viewer, windowID)
}

// RemoteCommandSocket is RemoteCommand on the tmux server named socket
// (tmux -L); "" is the default server. Tests point it at a private server.
func RemoteCommandSocket(socket, home, viewer, windowID string) (string, error) {
	sock := ""
	if socket != "" {
		if !sessionName.MatchString(socket) {
			return "", fmt.Errorf("invalid tmux socket name %q", socket)
		}
		sock = " -L " + quote(socket)
	}
	if !sessionName.MatchString(home) {
		return "", fmt.Errorf("invalid home session name %q", home)
	}
	if !sessionName.MatchString(viewer) {
		return "", fmt.Errorf("invalid viewer session name %q", viewer)
	}
	if !validWindowID(windowID) {
		return "", fmt.Errorf("invalid window ID %q", windowID)
	}
	return "exec tmux" + sock + " -u -C new-session -f pause-after=2 -t " + quote("="+home) +
		" -s " + quote(viewer) +
		` \; set-option -t ` + quote("="+viewer+":") + ` destroy-unattached on` +
		` \; select-window -t ` + quote("="+viewer+":"+windowID), nil
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// ResyncCommand is the single control-mode line that snapshots a pane without
// losing or duplicating output: pause it, capture the screen with SGR, read
// the modes (StateFormat), continue. The replies arrive as one %begin/%end
// block each, in that order.
func ResyncCommand(pane string) (string, error) {
	if !validPane(pane) {
		return "", fmt.Errorf("invalid pane ID %q", pane)
	}
	q := quote(pane)
	return "refresh-client -A " + quote(pane+":pause") + " ; capture-pane -p -e -t " + q +
		" ; display -p -t " + q + " " + quote(StateFormat) +
		" ; refresh-client -A " + quote(pane+":continue"), nil
}

// ResizeCommand resizes only the target window (resize-window), never the
// whole group as refresh-client -C would.
func ResizeCommand(window string, w, h int) (string, error) {
	if !validWindowID(window) {
		return "", fmt.Errorf("invalid window ID %q", window)
	}
	if w < 1 || h < 1 || w > 10000 || h > 10000 {
		return "", fmt.Errorf("invalid size %dx%d", w, h)
	}
	return "resize-window -t " + window + " -x " + strconv.Itoa(w) + " -y " + strconv.Itoa(h), nil
}

// UnsetSizeCommand gives the window back to automatic sizing on leave.
func UnsetSizeCommand(window string) (string, error) {
	if !validWindowID(window) {
		return "", fmt.Errorf("invalid window ID %q", window)
	}
	return "set-option -w -u -t " + window + " window-size", nil
}

// IsSplitLayout reports whether a tmux layout string has more than one pane
// (a split is written with [ ] or { }).
func IsSplitLayout(layout string) bool { return strings.ContainsAny(layout, "[{") }

// LayoutSize returns the window size in a layout string ("bb62,80x24,0,0,5").
func LayoutSize(layout string) (w, h int, ok bool) {
	_, rest, found := strings.Cut(layout, ",")
	if !found {
		return 0, 0, false
	}
	dims, _, _ := strings.Cut(rest, ",")
	ws, hs, found := strings.Cut(dims, "x")
	if !found {
		return 0, 0, false
	}
	w, err1 := strconv.Atoi(ws)
	h, err2 := strconv.Atoi(hs)
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return w, h, true
}
