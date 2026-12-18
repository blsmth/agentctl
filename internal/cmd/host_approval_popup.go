package cmd

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/blsmth/agentctl/internal/hooks"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/remoteapproval"
)

// hostApprovalClient is the subset of *hosts.Client the host approval popup
// uses (a seam for tests).
type hostApprovalClient interface {
	Approval(ctx context.Context, id string) (hosts.Approval, error)
	AnswerApproval(ctx context.Context, id, decision, payloadSHA256 string) error
}

// Seams for tests.
var (
	hostApprovalClientFn = func(name string) (hostApprovalClient, error) {
		c, err := hostClientFn(name)
		if err != nil {
			return nil, err
		}
		return c, nil
	}
	showApprovalPopupFn = hooks.ShowApprovalPopup
)

// hostAnswerTimeout bounds posting the decision to the host.
const hostAnswerTimeout = 15 * time.Second

// RunHostApprovalPopup implements the hidden `agentctl host-approval-popup
// --host H --id X` that this machine's serve (hostwatch) spawns for each
// approval a paired host is waiting on. It fetches the approval from the
// host, refuses it unless the host's payload hash matches the one computed
// here (build skew: nothing is shown), shows it in the approval popup, and
// posts the human's decision with that hash. Nothing is posted unless the
// human answered in the popup. SIGTERM (the host resolved the approval
// elsewhere) closes the popup and posts nothing.
func RunHostApprovalPopup(host, id string) error {
	if hostCallerIsAgent() {
		return errors.New("agentctl host-approval-popup is run by agentctl serve, not from an agent session")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	return runHostApprovalPopup(ctx, host, id)
}

func runHostApprovalPopup(ctx context.Context, host, id string) error {
	if err := hosts.ValidateName(host); err != nil {
		return err
	}
	if !remoteapproval.ValidID(id) {
		return fmt.Errorf("invalid approval id %q", id)
	}
	c, err := hostApprovalClientFn(host)
	if err != nil {
		return fmt.Errorf("host %s: %w", host, err)
	}
	fctx, cancel := context.WithTimeout(ctx, hostAnswerTimeout)
	a, err := c.Approval(fctx, id)
	cancel()
	if errors.Is(err, hosts.ErrApprovalNotPending) {
		logging.Log("host-approval-popup: %s approval %s: answered elsewhere", host, id)
		return nil
	}
	if err != nil {
		return fmt.Errorf("fetching %s approval %s: %w", host, id, err)
	}
	if !a.PayloadOK() {
		logging.Warn("host-approval-popup: %s approval %s: payload hash mismatch (build skew between this machine and %s); not shown, answer it on the phone", host, id, host)
		return nil
	}
	// The hash is of the approval as received; what is shown is the same
	// fields, cleaned of control sequences.
	hash := a.PayloadSHA256
	approved, decided := showApprovalPopupFn(ctx, hostApprovalArgs(host, a), a.DeadlineTime())
	if !decided || ctx.Err() != nil {
		logging.Log("host-approval-popup: %s approval %s: no answer on this machine", host, id)
		return nil
	}
	decision := remoteapproval.Deny
	if approved {
		decision = remoteapproval.Allow
	}
	actx, cancel := context.WithTimeout(context.Background(), hostAnswerTimeout)
	defer cancel()
	err = c.AnswerApproval(actx, id, decision, hash)
	if errors.Is(err, hosts.ErrApprovalNotPending) {
		logging.Log("host-approval-popup: %s approval %s: answered elsewhere (%v)", host, id, err)
		return nil
	}
	if err != nil {
		return fmt.Errorf("sending the %s decision for %s approval %s: %w", decision, host, id, err)
	}
	logging.Log("host-approval-popup: %s approval %s: %s sent", host, id, decision)
	return nil
}

// hostApprovalArgs builds the popup for a host's approval. Every string is
// the host's untrusted text, so it is cleaned (escape sequences and control
// characters removed; prompts keep their line breaks), and the asking agent
// is host-qualified so the popup says where the request comes from.
func hostApprovalArgs(host string, a hosts.Approval) hooks.DispatchPreviewArgs {
	d := a.Details
	hosts.CleanStrings(&d)
	d.Host = host
	asking := hosts.Clean(a.AskingAgent)
	if asking == "" {
		asking = "agent"
	}
	if w := hosts.Clean(a.WindowID); hosts.ValidWindowID(w) {
		asking += " (" + host + ":" + w + ")"
	} else {
		asking = host + ":" + asking
	}
	args := hooks.DispatchPreviewArgs{
		AgentName:   asking,
		TargetAgent: hosts.Clean(a.TargetAgent),
		Issue:       a.Issue,
		Prompt:      hosts.CleanText(a.Prompt),
		Command:     hosts.CleanText(a.Command),
		Account:     d.Account,
		Project:     d.Project,
		Details:     d,
	}
	switch a.Kind {
	case remoteapproval.KindBash:
		args.Kind = hooks.PreviewKindBash
		args.Details = remoteapproval.Details{Host: host}
	case remoteapproval.KindCron:
		args.Kind = hooks.PreviewKindCron
	case remoteapproval.KindTemplate:
		args.Kind = hooks.PreviewKindTemplate
		args.TemplateName = d.Template
		args.TemplateAction = strings.TrimSuffix(d.Mode, " template")
	default:
		args.Kind = hooks.PreviewKindDispatch
	}
	return args
}
