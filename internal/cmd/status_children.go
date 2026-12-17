package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/blsmth/agentctl/internal/closedlog"
	"github.com/blsmth/agentctl/internal/fleet"
)

// isChildOf reports whether a window with the given recorded dispatcher
// belongs to parentWID. spawned_by alone is only trusted when
// spawned_by_session is set (fleet.Meta.ParentTrusted); and when the parent's
// own session is known the two must agree, so a recycled window ID or a
// parent that has since started a new session does not adopt strangers.
func isChildOf(spawnedBy, spawnedBySession, parentWID, parentSession string) bool {
	if spawnedBy == "" || spawnedBy != parentWID || spawnedBySession == "" {
		return false
	}
	return parentSession == "" || spawnedBySession == parentSession
}

// isRemoteChildOf reports whether a remote window was dispatched to its host
// (`dispatch --host`) by parentWID on this machine: its remote_parent names
// this machine's controller ID on that host and the parent window, and the
// parent's session when that is known. Like isChildOf, a record without the
// dispatcher's session is not trusted.
func isRemoteChildOf(rp fleet.RemoteParent, controllerID, parentWID, parentSession string) bool {
	if controllerID == "" || rp.ControllerID != controllerID || rp.Window == "" || rp.Window != parentWID {
		return false
	}
	return rp.SessionID != "" && (parentSession == "" || rp.SessionID == parentSession)
}

// childRows keeps the rows dispatched by opts.ChildrenOf (the caller's own
// window when empty), then appends the parent's closed children when
// opts.IncludeClosed is set.
func childRows(rows []statusRow, groups []fleet.Group, opts StatusOptions) ([]statusRow, error) {
	ref := opts.ChildrenOf
	if ref == "" {
		if ref = resolveWhoami(whoamiSources()); ref == "" {
			return nil, fmt.Errorf("--children: cannot tell which window this is; pass a window (e.g. @12)")
		}
	}
	parentWID, parentSession, err := resolveParent(groups, ref)
	if err != nil {
		return nil, err
	}

	var out []statusRow
	live := map[string]bool{}
	var controllers map[string]string
	for _, sr := range rows {
		if sr.row.Remote != nil {
			if controllers == nil {
				controllers = hostControllerIDsFn()
			}
			if isRemoteChildOf(sr.row.Remote.RemoteParent, controllers[sr.group.Host], parentWID, parentSession) {
				out = append(out, sr)
			}
			continue
		}
		if isChildOf(sr.meta.SpawnedBy, sr.meta.SpawnedBySession, parentWID, parentSession) {
			out = append(out, sr)
			if sr.row.SessionID != "" {
				live[sr.row.SessionID] = true
			}
		}
	}
	if opts.IncludeClosed {
		out = append(out, closedChildRows(groups, parentWID, parentSession, live)...)
	}
	return out, nil
}

// resolveParent returns the window ID and current session ID of ref, which
// may be any form resolveTarget accepts (a handle too, live or closed). An @N
// that no live window has (the parent itself closed) still resolves, with an
// unknown session.
func resolveParent(groups []fleet.Group, ref string) (wid, session string, err error) {
	all := statusRowsFromGroups(groups, StatusOptions{})
	tgt, rerr := resolveTarget(all, loadSessionIndex(groups), ref)
	switch {
	case rerr == nil && tgt.closed != nil:
		return tgt.closed.Row.WindowID, tgt.closed.SessionID, nil
	case rerr == nil:
		return tgt.row.row.WindowID, tgt.row.row.SessionID, nil
	}
	if strings.HasPrefix(ref, "@") && !strings.Contains(ref, ".") && errors.Is(rerr, errNoWindow) {
		return ref, "", nil
	}
	return "", "", rerr
}

// closedChildRows builds rows for closed-ledger records dispatched by the
// parent, skipping sessions already listed live.
func closedChildRows(groups []fleet.Group, parentWID, parentSession string, live map[string]bool) []statusRow {
	recs := allClosed()
	ix := fleet.NewIndex(localGroups(groups), recs)
	var out []statusRow
	for _, r := range recs {
		if !isChildOf(r.SpawnedBy, r.SpawnedBySession, parentWID, parentSession) {
			continue
		}
		if r.SessionID != "" && live[r.SessionID] {
			continue
		}
		out = append(out, closedStatusRow(r, ix))
	}
	return out
}

// closedStatusRow adapts a closed record to a status row.
func closedStatusRow(r closedlog.Record, ix *fleet.Index) statusRow {
	row := fleet.RecordRow(r)
	row.State = "closed"
	row.Done = r.Done
	row.WorktreePath = r.Worktree
	row.Harness = r.Harness
	row.Name = firstNonEmpty(r.Instance, r.Agent)
	return statusRow{
		row:    row,
		group:  fleet.Group{Session: r.Session, Project: r.Project()},
		closed: true,
		handle: ix.HandleFor(r.SessionID),
		label:  fleet.Label(row, fleet.Scope{}),
		meta: fleet.Meta{
			WindowID:         r.WindowID,
			Mode:             r.Mode,
			Backend:          r.Backend,
			Account:          r.Account,
			Ticket:           r.Ticket,
			Branch:           r.Branch,
			WorktreeDir:      r.Worktree,
			SessionID:        r.SessionID,
			SpawnedBy:        r.SpawnedBy,
			SpawnedBySession: r.SpawnedBySession,
			PRNumber:         r.PRNumber,
			PRURL:            r.PRURL,
		},
	}
}
