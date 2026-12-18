package hooks

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/tui"
)

// hostApprovalLog prefixes the host approval popup's log lines.
const hostApprovalLog = "host-approval-popup"

// ShowApprovalPopup shows args in this machine's approval popup (the
// dispatch-preview TUI, any Kind) for an approval a paired host is waiting
// on, until the human answers, deadline passes, or ctx ends. The popup
// opens on the most recently active laptop client: there is no issuing
// window here.
//
// Unlike the hook gates it never offers the approval to this machine's
// phone (the host already offers it to the phones paired with it) and
// never marks a local window blocked. approved is true only for an allow
// the popup recorded; decided is false when nobody answered, no laptop
// client is attached, the popup could not be shown or failed to run (tmux
// exit 1 with no recorded verdict), or ctx ended, and then the caller must post nothing. When
// ctx ends while the popup is open, the popup is closed.
func ShowApprovalPopup(ctx context.Context, args DispatchPreviewArgs, deadline time.Time) (approved, decided bool) {
	limit := time.Now().Add(popupDeadline)
	if deadline.IsZero() || deadline.After(limit) {
		deadline = limit
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	target := selectPopupClient(listClients(), "")
	if target.Client == "" {
		// Nobody is attached to show it to: leave it to the phone.
		logging.Log("%s: no tmux client to show the approval on", hostApprovalLog)
		return false, false
	}
	contentWidth, vpHeight := dispatchPreviewFit()
	args.ContentWidth, args.VPHeight = contentWidth, vpHeight
	if args.Kind == "" || args.Kind == PreviewKindDispatch {
		args.VPHeight = dispatchPreviewVPHeight(vpHeight, args.Details)
	}

	tmp, err := os.CreateTemp("", "agentctl-host-approval-*")
	if err != nil {
		logging.Log("%s: creating the args file: %v", hostApprovalLog, err)
		return false, false
	}
	argsFile := tmp.Name()
	defer os.Remove(argsFile)
	defer os.Remove(popupResultPath(argsFile))
	if err := json.NewEncoder(tmp).Encode(args); err != nil {
		_ = tmp.Close()
		logging.Log("%s: writing the args file: %v", hostApprovalLog, err)
		return false, false
	}
	_ = tmp.Close()

	sz := clampPopupToClient(tui.DispatchPreviewMaxPopupSize(
		tui.WithContentWidth(args.ContentWidth),
		tui.WithMaxViewportHeight(args.VPHeight),
		tui.WithDetails(args.Details),
	))
	logging.Log("%s: showing %s approval host=%s agent=%s client=%q", hostApprovalLog, args.Kind, args.Details.Host, args.AgentName, target.Client)
	pr := runPopupLoop(ctx, target, hostApprovalLog, sz.Width, sz.Height, argsFile)
	switch pr.end {
	case popupVerdict:
		// Only a verdict the human recorded counts: a popup that failed to
		// run (tmux exit 1: client gone, no server) is no answer here, so
		// the host keeps waiting and the phone can still answer.
		if pr.recorded {
			return pr.approved, pr.decided
		}
		logging.Log("%s: the popup ended without an answer", hostApprovalLog)
	case popupExpired:
		if pr.popupOpen {
			if err := popupCloser(target.Client); err != nil {
				logging.Log("%s: closing the popup: %v", hostApprovalLog, err)
			}
		}
	}
	return false, false
}
