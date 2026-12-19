package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/blsmth/agentctl/internal/agent"
	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/dispatch"
	"github.com/blsmth/agentctl/internal/hosts"
)

// Seams for tests.
var (
	hostStore            = hosts.DefaultStore
	hostCallerIsAgent    = dispatch.CallerIsAgentSession
	hostCallerWindow     = dispatch.CallerAgentWindow
	hostNow              = time.Now
	hostLocalAgentNames  = localGlobalAgentNames
	hostLocalMachineName = localMachineName
)

// hostProbeTimeout bounds `host list`'s reachability check per host.
const hostProbeTimeout = 3 * time.Second

// clockSkewWarn is the clock difference `host doctor` warns about.
const clockSkewWarn = 30 * time.Second

// hostRequiredFeatures are the /healthz features the laptop relies on.
var hostRequiredFeatures = []string{hosts.FeatureController, "fleet", "events", "approvals"}

// errHostHumanOnly refuses `host add|rm` from an agent session, backing the
// hook rule that makes them human-only.
func errHostHumanOnly(sub string) error {
	msg := fmt.Sprintf("agentctl host %s is human-only: it hands out or drops a controller credential for another machine", sub)
	id, name := hostCallerWindow()
	switch {
	case id != "" && name != "":
		msg += fmt.Sprintf("; this shell is in tmux window %s, which hosts the agent session %q, so it was treated as an agent", id, name)
	case id != "":
		msg += fmt.Sprintf("; this shell is in tmux window %s, which has (or had) an agent session, so it was treated as an agent", id)
	default:
		msg += "; this shell was treated as an agent session"
	}
	return errors.New(msg + ". Run it in a brand-new tmux window or in a terminal outside tmux")
}

// HostAddOptions are `agentctl host add`'s arguments.
type HostAddOptions struct {
	Name        string
	URL         string
	Code        string
	Fingerprint string
}

// RunHostAdd pairs this machine with a remote agentctl serve as a
// controller: it probes /healthz (pinning the host's CA by fingerprint
// unless a public chain verifies), redeems the pairing code and saves the
// credential in a 0600 record under the serve state dir.
func RunHostAdd(ctx context.Context, w io.Writer, o HostAddOptions) error {
	if hostCallerIsAgent() {
		return errHostHumanOnly("add")
	}
	if err := hosts.ValidateName(o.Name); err != nil {
		return err
	}
	norm, err := hosts.NormalizeURL(o.URL)
	if err != nil {
		return err
	}
	code := strings.TrimSpace(o.Code)
	if code == "" {
		return errors.New("--code is required: run `agentctl serve pair --controller` on the host")
	}
	store, err := hostStore()
	if err != nil {
		return err
	}
	if store.Exists(o.Name) {
		return fmt.Errorf("host %s is already paired: run `agentctl host rm %s` first", o.Name, o.Name)
	}

	pin, health, err := hosts.Probe(ctx, norm, o.Fingerprint)
	if err != nil {
		return err
	}
	if !slices.Contains(health.Features, hosts.FeatureController) {
		return fmt.Errorf("the host's agentctl (%s) does not accept controllers: upgrade it", orUnknown(health.Version))
	}
	h := hosts.Host{Name: o.Name, URL: norm, CAPEM: pin.CAPEM, CASHA256: pin.CASHA256}
	c, err := hosts.NewClient(h)
	if err != nil {
		return err
	}
	res, err := c.Pair(ctx, code, hostLocalMachineName())
	if err != nil {
		return fmt.Errorf("pairing with %s: %w", norm, err)
	}
	h.ControllerID, h.Token, h.Scopes = res.ControllerID, res.Token, res.Scopes
	h.PairedAt = hostNow().UTC()
	h.RemoteVersion = res.Version
	if err := store.Save(h); err != nil {
		// Do not leave a credential on the host that nothing here holds.
		if rc, cerr := hosts.NewClient(h); cerr == nil {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hostProbeTimeout)
			_ = rc.RevokeSelf(rctx)
			cancel()
		}
		return fmt.Errorf("saving host %s: %w", o.Name, err)
	}

	fmt.Fprintf(w, "Paired host %s (%s, agentctl %s).\n", o.Name, norm, orUnknown(res.Version))
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "controller id:\t%s\n", res.ControllerID)
	fmt.Fprintf(tw, "scopes:\t%s\n", strings.Join(res.Scopes, ","))
	if pin.CASHA256 != "" {
		fmt.Fprintf(tw, "trust:\tpinned CA %s\n", pin.CASHA256)
	} else {
		fmt.Fprintf(tw, "trust:\tpublicly trusted certificate\n")
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "\nCheck it with: agentctl host doctor %s\n", o.Name)
	return nil
}

// hostListEntry is one `host list --json` row. It never carries the token.
type hostListEntry struct {
	Name         string     `json:"name"`
	URL          string     `json:"url"`
	Scopes       []string   `json:"scopes"`
	ControllerID string     `json:"controller_id"`
	PairedAt     time.Time  `json:"paired_at"`
	Pinned       bool       `json:"pinned"`
	Reachable    bool       `json:"reachable"`
	Version      string     `json:"version,omitempty"`
	Error        string     `json:"error,omitempty"`
	LastEvent    *time.Time `json:"last_event,omitempty"`
}

// RunHostList lists the paired hosts with a live /healthz check of each.
func RunHostList(ctx context.Context, w io.Writer, asJSON bool) error {
	store, err := hostStore()
	if err != nil {
		return err
	}
	list, listErr := store.List()
	entries := make([]hostListEntry, len(list))
	var wg sync.WaitGroup
	for i, h := range list {
		entries[i] = hostListEntry{
			Name: h.Name, URL: h.URL, Scopes: h.Scopes, ControllerID: h.ControllerID,
			PairedAt: h.PairedAt, Pinned: h.CAPEM != "",
		}
		if t, ok := hosts.LastEvent(store.Root(), h.Name); ok {
			entries[i].LastEvent = &t
		}
		wg.Go(func() {
			e := &entries[i]
			c, err := hosts.NewClient(h)
			if err != nil {
				e.Error = err.Error()
				return
			}
			pctx, cancel := context.WithTimeout(ctx, hostProbeTimeout)
			defer cancel()
			health, err := c.Healthz(pctx)
			if err != nil {
				e.Error = err.Error()
				return
			}
			e.Reachable, e.Version = true, health.Version
		})
	}
	wg.Wait()

	if asJSON {
		if entries == nil {
			entries = []hostListEntry{}
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(entries); err != nil {
			return err
		}
		return listErr
	}
	if len(entries) == 0 && listErr == nil {
		fmt.Fprintln(w, "No remote hosts. Pair one with: agentctl host add <name> <url> --code <code> [--fingerprint <sha256>]")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tURL\tSCOPES\tREACHABLE\tVERSION\tLAST EVENT")
	for _, e := range entries {
		reach := "yes"
		if !e.Reachable {
			reach = "no"
		}
		last := "-"
		if e.LastEvent != nil {
			last = e.LastEvent.Local().Format("2006-01-02 15:04:05")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", e.Name, e.URL, strings.Join(e.Scopes, ","), reach, orDash(e.Version), last)
	}
	_ = tw.Flush()
	for _, e := range entries {
		if e.Error != "" {
			fmt.Fprintf(w, "%s: %s\n", e.Name, e.Error)
		}
	}
	return listErr
}

// RunHostRm revokes this machine's controller credential on the host (best
// effort: an unreachable host is reported, not fatal) and deletes the
// local record.
func RunHostRm(ctx context.Context, w io.Writer, name string) error {
	if hostCallerIsAgent() {
		return errHostHumanOnly("rm")
	}
	if err := hosts.ValidateName(name); err != nil {
		return err
	}
	store, err := hostStore()
	if err != nil {
		return err
	}
	if !store.Exists(name) {
		return fmt.Errorf("no host %q (see agentctl host list)", name)
	}
	revoked := false
	var revokeErr error
	h, err := store.Load(name)
	if err != nil {
		revokeErr = err
	} else if c, err := hosts.NewClient(h); err != nil {
		revokeErr = err
	} else {
		rctx, cancel := context.WithTimeout(ctx, hostProbeTimeout)
		revokeErr = c.RevokeSelf(rctx)
		cancel()
		revoked = revokeErr == nil
	}
	if err := store.Remove(name); err != nil {
		return err
	}
	if revoked {
		fmt.Fprintf(w, "Removed host %s and revoked its controller credential on the host.\n", name)
		return nil
	}
	ref := "this machine's controller"
	if h.ControllerID != "" {
		ref = h.ControllerID
	}
	fmt.Fprintf(w, "Removed host %s. Could not revoke the credential on the host (%v):\nrun `agentctl serve devices rm %s` there.\n", name, revokeErr, ref)
	return nil
}

// doctorReport collects `host doctor` findings.
type doctorReport struct {
	w     io.Writer
	fails int
}

func (r *doctorReport) ok(format string, a ...any)   { r.line("ok  ", format, a...) }
func (r *doctorReport) warn(format string, a ...any) { r.line("warn", format, a...) }
func (r *doctorReport) fail(format string, a ...any) {
	r.fails++
	r.line("FAIL", format, a...)
}

func (r *doctorReport) line(tag, format string, a ...any) {
	fmt.Fprintf(r.w, "%s  %s\n", tag, fmt.Sprintf(format, a...))
}

// RunHostDoctor checks a paired host: reachability and trust, version and
// feature skew, allow_write, phone-off, the credential and its scopes,
// clock skew, and which global agents exist on one side only.
func RunHostDoctor(ctx context.Context, w io.Writer, name, localVersion string) error {
	store, err := hostStore()
	if err != nil {
		return err
	}
	h, err := store.Load(name)
	if err != nil {
		return err
	}
	r := &doctorReport{w: w}
	fmt.Fprintf(w, "host %s (%s)\n", h.Name, h.URL)
	c, err := hosts.NewClient(h)
	if err != nil {
		r.fail("record: %v", err)
		return doctorResult(r)
	}

	health, err := c.Healthz(ctx)
	if err != nil {
		r.fail("reach: %v", err)
		return doctorResult(r)
	}
	if h.CAPEM != "" {
		r.ok("reach: TLS verified against the pinned CA %s", h.CASHA256)
	} else {
		r.ok("reach: TLS verified against the system roots")
	}
	switch {
	case localVersion == "" || health.Version == "":
		r.warn("version: host %s, here %s", orUnknown(health.Version), orUnknown(localVersion))
	case health.Version != localVersion:
		r.warn("version: host runs %s, this machine %s", health.Version, localVersion)
	default:
		r.ok("version: %s on both", health.Version)
	}
	var missing []string
	for _, f := range hostRequiredFeatures {
		if !slices.Contains(health.Features, f) {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		r.fail("features: the host lacks %s: upgrade its agentctl", strings.Join(missing, ", "))
	} else {
		r.ok("features: %s", strings.Join(hostRequiredFeatures, ", "))
	}
	if slices.Contains(health.Features, "write") {
		r.ok("allow_write: on")
	} else if h.Allows(hosts.ScopeAct) {
		r.warn("allow_write: off on the host, so the act scope does nothing (set serve.allow_write there)")
	}
	if health.PhoneOff {
		r.warn("phone access is off on the host: its approvals are not offered to this machine either (agentctl serve start there)")
	}

	r.ok("scopes: %s", strings.Join(h.Scopes, ","))
	if !h.Allows(hosts.ScopeRead) {
		r.warn("credential: no read scope, skipping the checks that need it")
		return doctorResult(r)
	}
	before := hostNow()
	info, err := c.HostInfo(ctx)
	after := hostNow()
	if err != nil {
		if apiErr, ok := errors.AsType[*hosts.APIError](err); ok && apiErr.Status == http.StatusUnauthorized {
			r.fail("credential: refused by the host (revoked?): run `agentctl host rm %s` and pair again", h.Name)
		} else {
			r.fail("credential: %v", err)
		}
		return doctorResult(r)
	}
	r.ok("credential: accepted")
	if st, err := time.Parse(time.RFC3339Nano, info.ServerTime); err != nil {
		r.warn("clock: the host sent no usable server_time")
	} else {
		skew := st.Sub(before.Add(after.Sub(before) / 2)).Round(time.Second)
		if skew.Abs() > clockSkewWarn {
			r.warn("clock: the host is %s off this machine", skew)
		} else {
			r.ok("clock: within %s", clockSkewWarn)
		}
	}

	remote, err := c.Agents(ctx)
	if err != nil {
		r.warn("agents: %v", err)
		return doctorResult(r)
	}
	local, err := hostLocalAgentNames()
	if err != nil {
		r.warn("agents: listing this machine's agents: %v", err)
		return doctorResult(r)
	}
	var remoteNames []string
	for _, a := range remote {
		if a.Scope == "global" {
			remoteNames = append(remoteNames, a.Name)
		}
	}
	onlyHere, onlyThere := diffNames(local, remoteNames)
	if len(onlyHere) == 0 && len(onlyThere) == 0 {
		r.ok("agents: the same %d global agents on both", len(local))
	}
	if len(onlyHere) > 0 {
		r.warn("agents only on this machine: %s", strings.Join(onlyHere, ", "))
	}
	if len(onlyThere) > 0 {
		r.warn("agents only on the host: %s", strings.Join(onlyThere, ", "))
	}
	return doctorResult(r)
}

func doctorResult(r *doctorReport) error {
	if r.fails > 0 {
		return fmt.Errorf("%d check(s) failed", r.fails)
	}
	return nil
}

// diffNames returns the names only in a and only in b, sorted.
func diffNames(a, b []string) (onlyA, onlyB []string) {
	for _, n := range a {
		if !slices.Contains(b, n) {
			onlyA = append(onlyA, n)
		}
	}
	for _, n := range b {
		if !slices.Contains(a, n) {
			onlyB = append(onlyB, n)
		}
	}
	slices.Sort(onlyA)
	slices.Sort(onlyB)
	return slices.Compact(onlyA), slices.Compact(onlyB)
}

// localGlobalAgentNames lists this machine's global agents (the registry
// the host's GET /v1/agents reports with scope "global").
func localGlobalAgentNames() ([]string, error) {
	found, err := agent.DiscoverAll(config.Load(), nil)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, a := range found {
		if a.Scope == agent.ScopeGlobal {
			names = append(names, a.Name)
		}
	}
	return names, nil
}

// localMachineName is the name sent when pairing (the host's `serve pair
// --name` wins over it).
func localMachineName() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "agentctl"
	}
	h, _, _ = strings.Cut(h, ".")
	return h
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown version"
	}
	return s
}
