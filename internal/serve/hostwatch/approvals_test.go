package hostwatch

import (
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blsmth/agentctl/internal/hosts"
)

func approvalIDs(list []HostApproval) []string {
	var out []string
	for _, a := range list {
		out = append(out, a.Host+":"+a.Approval.ID)
	}
	return out
}

// TestApprovalsTracked: the phone's list of host approvals holds those the
// laptop could verify, whatever the popup setting, and every way an
// approval stops being pending clears it: resolved on the host, past its
// deadline, or the host's stream dropping (it replays its pending ones on
// reconnect).
func TestApprovalsTracked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newRemoteEnv(t, hosts.ScopeRead, hosts.ScopeApprove)
		e.cfg.ApprovalPopups = new(false)
		var changes atomic.Int32
		e.start(t, Local{Changed: func() { changes.Add(1) }}, nil)
		defer e.stop()
		synctest.Wait()

		a1, a2 := approvalFor(approvalID(1)), approvalFor(approvalID(2))
		skew := approvalFor(approvalID(3))
		skew.Command += " --more"
		before := changes.Load()
		e.fs.ch <- dataEvent(t, "approval", a1)
		e.fs.ch <- dataEvent(t, "approval", skew)
		e.fs.ch <- dataEvent(t, "approval", a2)
		synctest.Wait()
		if got := approvalIDs(e.w.Approvals()); len(got) != 2 || got[0] != "homelab:"+a1.ID || got[1] != "homelab:"+a2.ID {
			t.Fatalf("approvals = %v", got)
		}
		if changes.Load() == before {
			t.Error("serve was not told of new approvals")
		}

		e.fs.ch <- dataEvent(t, "approval_resolved", hosts.ApprovalResolved{ID: a1.ID})
		synctest.Wait()
		if got := approvalIDs(e.w.Approvals()); len(got) != 1 || got[0] != "homelab:"+a2.ID {
			t.Fatalf("after resolve: %v", got)
		}

		time.Sleep(2 * time.Minute) // past a2's deadline (synctest clock)
		if got := e.w.Approvals(); len(got) != 0 {
			t.Fatalf("expired approval still listed: %v", approvalIDs(got))
		}

		a4 := approvalFor(approvalID(4))
		e.fs.ch <- dataEvent(t, "approval", a4)
		synctest.Wait()
		if len(e.w.Approvals()) != 1 {
			t.Fatal("a4 not listed")
		}
		e.fs.ch <- hosts.Event{Type: hosts.EventDisconnected, Err: errors.New("connection reset")}
		synctest.Wait()
		if got := e.w.Approvals(); len(got) != 0 {
			t.Fatalf("approvals survive a disconnect: %v", approvalIDs(got))
		}
	})
}

// A credential without the approve scope cannot answer, so nothing is
// listed.
func TestApprovalsNeedApproveScope(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newRemoteEnv(t, hosts.ScopeRead, hosts.ScopeAct)
		e.start(t, Local{}, nil)
		defer e.stop()
		e.fs.ch <- dataEvent(t, "approval", approvalFor(approvalID(1)))
		synctest.Wait()
		if got := e.w.Approvals(); len(got) != 0 {
			t.Fatalf("listed %v", approvalIDs(got))
		}
	})
}

// Stopping the watcher (serve stopping, the record removed) clears the
// host's approvals.
func TestApprovalsClearedOnStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newRemoteEnv(t, hosts.ScopeRead, hosts.ScopeApprove)
		e.start(t, Local{}, nil)
		e.fs.ch <- dataEvent(t, "approval", approvalFor(approvalID(1)))
		synctest.Wait()
		if len(e.w.Approvals()) != 1 {
			t.Fatal("not listed")
		}
		e.stop()
		if got := e.w.Approvals(); len(got) != 0 {
			t.Fatalf("listed after stop: %v", approvalIDs(got))
		}
	})
}
