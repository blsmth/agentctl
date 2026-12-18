package tui

import (
	"reflect"

	"github.com/blsmth/agentctl/internal/fleet"

	tea "charm.land/bubbletea/v2"
)

// renderCache memoises the hub's View. Bubble Tea calls View after every
// Update and the hub receives ~7 poll messages per second, most of which
// change nothing drawn. The cache is shared by every copy of the model (a
// pointer), so View on the model Update returned sees what Update recorded.
//
// The rule is conservative: every Update bumps gen unless its handler said
// nothing drawn changed (noRedraw). A handler that forgets to say so merely
// costs a redraw; it can never leave a stale frame. The poll tick always
// bumps, so relative times and expiring notices advance once a second.
type renderCache struct {
	gen      uint64 // bumped by every Update that may change the view
	noop     bool   // set by a handler during the current Update
	drawnGen uint64
	drawn    bool
	view     tea.View
	renders  int // full renders performed (test seam)
}

// noRedraw tells the cache the message being handled changed nothing drawn.
func (m *FleetModel) noRedraw() {
	if m.rc != nil {
		m.rc.noop = true
	}
}

func (rc *renderCache) beginUpdate() { rc.noop = false }

func (rc *renderCache) endUpdate() {
	if !rc.noop {
		rc.gen++
	}
}

// sameValue reports whether two loaded datasets are equal, by deep value.
func sameValue[T any](a, b T) bool { return reflect.DeepEqual(a, b) }

// viewDrawState is the part of the model a viewer poll can change: the
// selection, the lines it lies on, scroll and the live-pane hand-off marks.
type viewDrawState struct {
	selSession, selWindowID, selSchedule string
	selIsHeader                          bool
	liveShown, liveFailed                string
	nLines, scroll                       int
}

func (m FleetModel) viewDrawState() viewDrawState {
	return viewDrawState{m.selSession, m.selWindowID, m.selSchedule, m.selIsHeader, m.liveShown, m.liveFailed, len(m.lines), m.scrollOffset}
}

// unchangedLoad reports whether a fleet load carries exactly what the model
// already shows, so the rebuild (lines, search index, selection) can be
// skipped. Anything that makes the rebuild depend on more than the groups
// (a previous load error, a first load, pending title holds or focus, an
// empty-state change) takes the full path.
func (m *FleetModel) unchangedLoad(msg fleetLoadedMsg) bool {
	if !m.loaded || m.loadErr != nil || msg.err != nil || len(m.titleHolds) > 0 || m.linesFilter != m.filter || m.pendingFocus != nil {
		return false
	}
	if msg.display != m.display || len(msg.groups) != len(m.groups) {
		return false
	}
	fleet.TagWaiting(msg.groups) // the model's groups are tagged; compare like with like
	if !sameValue(m.groups, msg.groups) {
		return false
	}
	// A view setting changed since the last build (a filter set without a
	// relayout) can leave the selection where a rebuild would move it.
	probe := *m
	probe.resolveSelection()
	return probe.viewDrawState() == m.viewDrawState() && probe.selClosed == m.selClosed
}
