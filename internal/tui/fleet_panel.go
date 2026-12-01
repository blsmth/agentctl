package tui

import (
	"math"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/blsmth/agentctl/internal/theme"
)

// Anchored panels: small bordered boxes drawn over the hub list at a screen
// position, used by the "+ open" new-session dropdown and the project panel
// (right click on a project header). They share the look (accent rounded
// border, one column of padding), the width rule (a preferred width, the
// whole content width below fleetNsNarrow) and the slide-in: height 0 to
// full over fleetNsSlideDur with an ease-out curve; closing is instant. Each
// panel keeps its own tick message and generation counter, so a tick of one
// earlier open never advances another.

// fleetPanelAnim is a panel's slide-in state: while animOn the panel shows
// animP (0..1) of its full height.
type fleetPanelAnim struct {
	animOn    bool
	animP     float64
	animStart time.Time
}

// startSlide restarts the slide-in from height 0.
func (a *fleetPanelAnim) startSlide() {
	a.animOn, a.animP, a.animStart = true, 0, fleetNow()
}

// advanceSlide moves the slide-in to the current time (ease-out) and reports
// whether another frame is needed. A settled panel stays settled.
func (a *fleetPanelAnim) advanceSlide() bool {
	if !a.animOn {
		return false
	}
	t := float64(fleetNow().Sub(a.animStart)) / float64(fleetNsSlideDur)
	if t >= 1 {
		a.animOn, a.animP = false, 1
		return false
	}
	t = math.Max(t, 0)
	a.animP = 1 - math.Pow(1-t, 3)
	return true
}

// slideRows is how many of full rows show at this point of the slide-in.
func (a fleetPanelAnim) slideRows(full int) int {
	if !a.animOn {
		return full
	}
	return int(math.Round(float64(full) * a.animP))
}

// fleetPanelWidth is a panel's width (border included) on a cw-wide content
// area: pref, clamped to cw, and all of cw below fleetNsNarrow.
func fleetPanelWidth(cw, pref int) int {
	if cw < fleetNsNarrow {
		return cw
	}
	return min(pref, cw)
}

// fleetPanelBox draws rows (each already padded to the inner width) in the
// panel border and returns one string per screen row.
func fleetPanelBox(rows []string) []string {
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(theme.Current().Accent)).
		Padding(0, 1).
		Render(strings.Join(rows, "\n"))
	return strings.Split(box, "\n")
}

// fleetPanelRect is a panel's visible screen rectangle.
type fleetPanelRect struct{ x, y, w, h int }

// contains reports whether the screen cell (x, y) is inside the rectangle.
func (r fleetPanelRect) contains(x, y int) bool {
	return x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h
}

// withPanel draws the first h rows of lines over list at r's position.
func (m FleetModel) withPanel(list string, lines []string, r fleetPanelRect) string {
	if r.h <= 0 {
		return list
	}
	total := len(strings.Split(list, "\n"))
	return compositeOverlayAt(list, strings.Join(lines[:min(r.h, len(lines))], "\n"), r.x, r.y, m.contentWidth(), total)
}
