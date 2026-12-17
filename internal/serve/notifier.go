package serve

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/serve/fleetwatch"
	"github.com/blsmth/agentctl/internal/textutil"
)

const (
	// flapWindow suppresses a repeat push of the same kind for a window: a
	// hook state that flaps blocked/working/blocked must not buzz the phone
	// each time.
	flapWindow = 30 * time.Second
	// prGrace is how long a done push for a dispatched window waits for
	// dispatch completion to record the PR, so "PR #N ready" is not
	// preempted by a plain "finished".
	prGrace = 20 * time.Second
	// notifyBuffer is the outgoing queue's capacity. The bus is never
	// blocked: when the queue is full the new message is dropped and the
	// queued (older) ones are kept.
	notifyBuffer = 32
)

// episode is the push state of one window.
type episode struct {
	status string // last seen: blocked, working, done, idle
	win    fleet.Window

	blockedAt   time.Time // start of the current blocked episode
	reminded    bool      // reminder sent (or deliberately skipped) this episode
	lastBlocked time.Time // last blocked push, for flap suppression
	lastDone    time.Time

	doneDeadline time.Time // non-zero: done push waiting for the PR until then

	// owed: a blocked push (or reminder) was held because the laptop was in
	// use; one push is due when it goes idle, if still blocked.
	owed bool
}

// heldApproval is an approval push held while the laptop was in use.
type heldApproval struct {
	msg      Message
	deadline time.Time
	// artifact marks a held new-artifact push: it has no pending answer to
	// check, so only its deadline drops it.
	artifact bool
	project  string // of a held artifact, re-checked against mutes and quiet hours on release
}

// artifactHoldFor is how long a new-artifact push waits for the laptop to go
// idle before it is dropped as stale.
const artifactHoldFor = 12 * time.Hour

// Notifier turns fleet bus events into push messages. The decision logic
// (handle, tick) is synchronous and clock-driven so tests run it with a fake
// clock; Run wires it to a bus and a delivery queue.
type Notifier struct {
	cfg     config.ServePushConfig
	now     func() time.Time
	deliver func(Message)

	// laptop, when set, holds pushes while someone is using the laptop
	// (serve.push.quiet_when_laptop_active). approvalPending reports whether
	// a held approval is still waiting for an answer.
	laptop          *laptopActivity
	approvalPending func(id string) bool

	mu       sync.Mutex
	episodes map[string]*episode
	held     map[string]heldApproval // approval ID -> held push
}

// NewNotifier returns a Notifier that hands messages to deliver.
func NewNotifier(cfg config.ServePushConfig, now func() time.Time, deliver func(Message)) *Notifier {
	if now == nil {
		now = time.Now
	}
	return &Notifier{cfg: cfg, now: now, deliver: deliver, episodes: make(map[string]*episode), held: make(map[string]heldApproval)}
}

// SetLaptop makes the notifier hold pushes while l reports the laptop in use:
// a done push is dropped; a blocked agent, an approval and a new artifact are
// pushed once when the laptop goes idle if still blocked or pending (pending
// reports that; nil means always). A held artifact is dropped instead if its
// project was muted or quiet hours began meanwhile. Call before Run.
func (n *Notifier) SetLaptop(l *laptopActivity, pending func(id string) bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.laptop, n.approvalPending = l, pending
}

// laptopQuietLocked reports whether a push should be held back for the laptop,
// logging the suppressed push when so. It only reads the cached answer (Peek),
// so no probe ever runs under n.mu. When the answer is unknown (no probe yet,
// or a stale one), holdUnknown decides: pushes that are held and replayed on
// idle (blocked, reminder, approval, artifact) wait for the refresh; a done push,
// which would be lost, goes out and Sender.Broadcast makes the final call.
// Held-capable pushes are marked LaptopChecked so Broadcast does not re-decide.
func (n *Notifier) laptopQuietLocked(kind, tag, note string, holdUnknown bool) bool {
	active, known := n.laptop.Peek()
	if !known {
		if !holdUnknown {
			return false
		}
		pushLogf("push: kind=%s tag=%s suppressed, laptop state unknown%s", kind, redactArtifactIDs(tag), note)
		return true
	}
	if !active {
		return false
	}
	pushLogf("push: kind=%s tag=%s suppressed, laptop active%s", kind, redactArtifactIDs(tag), note)
	return true
}

// Approval pushes an approval now, or holds it while the laptop is in use
// until the laptop goes idle or deadline passes. The approval stays
// answerable from the phone app either way.
func (n *Notifier) Approval(id string, msg Message, deadline time.Time) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.laptopQuietLocked(msg.Kind, msg.Tag, " (held until idle)", true) {
		n.held[id] = heldApproval{msg: msg, deadline: deadline}
		return
	}
	n.deliverChecked(msg)
}

// deliverChecked delivers a push the notifier already weighed against the
// laptop, so the Sender does not apply a second, possibly disagreeing check.
func (n *Notifier) deliverChecked(msg Message) {
	msg.LaptopChecked = true
	n.deliver(msg)
}

func winKey(w fleet.Window) string { return w.Session + "\x00" + w.WindowID }

// Seed records the windows present at startup without notifying about them: a
// restart must not re-announce every blocked agent.
func (n *Notifier) Seed(groups []fleetwatch.Group) {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.now()
	for _, g := range groups {
		for _, w := range g.Windows {
			if w.Host != "" {
				continue // see observeLocked
			}
			ep := &episode{status: fleetwatch.Status(w), win: w}
			if ep.status == "blocked" {
				ep.blockedAt, ep.reminded = now, true
			}
			n.episodes[winKey(w)] = ep
		}
	}
}

// Handle processes one bus event.
func (n *Notifier) Handle(ev fleetwatch.Event) {
	n.mu.Lock()
	defer n.mu.Unlock()
	switch ev.Kind {
	case fleetwatch.KindTransition:
		n.observeLocked(ev.Window)
	case fleetwatch.KindWindow:
		// A rendered field changed. Besides state, the PR URL arriving after
		// the done transition matters.
		n.observeLocked(ev.Window)
	case fleetwatch.KindFleet:
		// Events were dropped; compare against what we know.
		for _, g := range ev.Fleet {
			for _, w := range g.Windows {
				n.observeLocked(w)
			}
		}
	case fleetwatch.KindGone:
		delete(n.episodes, ev.Session+"\x00"+ev.WindowID)
	case fleetwatch.KindArtifact:
		if ev.Artifact.Action == fleetwatch.ArtifactAdd {
			n.fireArtifactLocked(ev.Artifact, n.now())
		}
	}
}

// fireArtifactLocked pushes a newly published artifact: its title, "agent ·
// project", and the viewer route. Never its content. Updates do not push;
// --no-notify, serve.push.artifacts, muted projects and quiet hours apply.
func (n *Notifier) fireArtifactLocked(a fleetwatch.ArtifactChange, now time.Time) {
	tag := redactArtifactIDs("artifact:" + a.ID)
	skip := func(reason string) {
		pushLogf("push: kind=artifact tag=%s skipped, %s", tag, reason)
	}
	switch {
	case !n.cfg.ArtifactsEnabled():
		skip("serve.push.artifacts is off")
		return
	case a.NoNotify:
		skip("published with --no-notify")
		return
	case slices.Contains(n.cfg.MutedProjects, a.Project):
		skip(fmt.Sprintf("project %q is muted", a.Project))
		return
	case InQuietHours(n.cfg.QuietHours, now):
		skip("quiet hours")
		return
	}
	msg := artifactMessage(a)
	if n.laptopQuietLocked(msg.Kind, msg.Tag, " (held until idle)", true) {
		n.held[msg.Tag] = heldApproval{msg: msg, deadline: now.Add(artifactHoldFor), artifact: true, project: a.Project}
		return
	}
	pushLogf("push: kind=artifact tag=%s queued", tag)
	n.deliverChecked(msg)
}

// artifactMessage is the push for a new artifact.
func artifactMessage(a fleetwatch.ArtifactChange) Message {
	var parts []string
	for _, p := range []string{textutil.OneLine(a.Agent), textutil.OneLine(a.Project)} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	body := "New artifact"
	if len(parts) > 0 {
		body = fleet.TruncateWords(strings.Join(parts, " · "), pushBodyBudget)
	}
	title := textutil.OneLine(a.Title)
	if title == "" {
		title = "New artifact"
	}
	return Message{
		Title: fleet.TruncateWords(title, pushBodyBudget),
		Body:  body,
		URL:   artifactViewerURL(a.ID),
		Tag:   "artifact:" + a.ID,
		Kind:  "artifact",
	}
}

// observeLocked compares w with the window's tracked state and fires triggers.
func (n *Notifier) observeLocked(w fleet.Window) {
	if w.Host != "" {
		// A remote host pushes its own windows to the phones paired with
		// it; the laptop never does, so nothing is sent twice.
		return
	}
	now := n.now()
	k := winKey(w)
	to := fleetwatch.Status(w)
	ep, known := n.episodes[k]
	if !known {
		// First sight of a window that appeared after startup: a window
		// that starts out blocked or done is worth a push; idle/working is not.
		ep = &episode{status: "idle"}
		n.episodes[k] = ep
	}
	from := ep.status
	ep.status, ep.win = to, w

	if from != to {
		switch to {
		case "blocked":
			ep.blockedAt, ep.reminded = now, false
			n.fireBlockedLocked(ep, w, now)
		case "done":
			n.startDoneLocked(ep, w, now)
		}
		if from == "blocked" {
			ep.blockedAt, ep.reminded, ep.owed = time.Time{}, false, false // re-arm
		}
		if from == "done" {
			ep.doneDeadline = time.Time{}
		}
		return
	}
	// Same status: a done window whose PR just got recorded.
	if to == "done" && !ep.doneDeadline.IsZero() && w.PRURL != "" {
		n.sendDoneLocked(ep, w, now)
	}
}

// Tick fires time-based triggers: blocked reminders, done pushes whose PR
// grace period ran out, and the pushes held while the laptop was in use once
// it goes idle. Call it about once a second.
func (n *Notifier) Tick() {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.now()
	remind := time.Duration(n.cfg.EffectiveBlockedReminderMinutes()) * time.Minute
	for _, ep := range n.episodes {
		if !ep.doneDeadline.IsZero() && !now.Before(ep.doneDeadline) && ep.status == "done" {
			n.sendDoneLocked(ep, ep.win, now)
		}
		if remind > 0 && ep.status == "blocked" && !ep.reminded && !ep.blockedAt.IsZero() && now.Sub(ep.blockedAt) >= remind {
			ep.reminded = true // once per episode, even if suppressed
			n.fireReminderLocked(ep, now.Sub(ep.blockedAt))
		}
	}
	n.flushHeldLocked(now)
}

// flushHeldLocked pushes what was held while the laptop was in use, once it
// is idle: each approval still pending, and one push per agent still blocked.
// Everything else that happened meanwhile is not replayed. The laptop is
// probed only while something is held.
func (n *Notifier) flushHeldLocked(now time.Time) {
	for id, h := range n.held {
		var drop string
		switch {
		case !now.Before(h.deadline):
			drop = "expired"
		case h.artifact && slices.Contains(n.cfg.MutedProjects, h.project):
			drop = "project muted"
		case h.artifact && InQuietHours(n.cfg.QuietHours, now):
			drop = "quiet hours"
		case !h.artifact && n.approvalPending != nil && !n.approvalPending(id):
			drop = "no longer pending"
		}
		if drop != "" {
			pushLogf("push: kind=%s tag=%s held push dropped, %s", h.msg.Kind, redactArtifactIDs(h.msg.Tag), drop)
			delete(n.held, id)
		}
	}
	owed := false
	for _, ep := range n.episodes {
		if ep.owed && ep.status != "blocked" {
			ep.owed = false
		}
		owed = owed || ep.owed
	}
	if len(n.held) == 0 && !owed {
		return
	}
	if active, known := n.laptop.Peek(); active || !known {
		return // in use, or wait for the refresh
	}
	for id, h := range n.held {
		delete(n.held, id)
		msg := h.msg
		msg.TTL = max(int(h.deadline.Sub(now).Seconds()), 1)
		pushLogf("push: kind=%s tag=%s laptop idle, sending held push", msg.Kind, redactArtifactIDs(msg.Tag))
		n.deliverChecked(msg)
	}
	for _, ep := range n.episodes {
		if !ep.owed {
			continue
		}
		// The owed push stands in for the reminder: one push per episode.
		ep.owed, ep.reminded = false, true
		if !n.cfg.BlockedEnabled() || !n.allowedLocked(ep.win, now) {
			continue
		}
		ep.lastBlocked = now
		msg := blockedMessage(ep.win, "Needs permission")
		if d := now.Sub(ep.blockedAt); !ep.blockedAt.IsZero() && d >= time.Minute {
			msg = blockedMessage(ep.win, fmt.Sprintf("Still blocked %d min", int(d.Minutes())))
		}
		pushLogf("push: kind=%s tag=%s laptop idle, sending held push", msg.Kind, msg.Tag)
		n.deliverChecked(msg)
	}
}

func (n *Notifier) fireBlockedLocked(ep *episode, w fleet.Window, now time.Time) {
	if !n.cfg.BlockedEnabled() || !n.allowedLocked(w, now) {
		return
	}
	if !ep.lastBlocked.IsZero() && now.Sub(ep.lastBlocked) < flapWindow {
		return
	}
	msg := blockedMessage(w, "Needs permission")
	if n.laptopQuietLocked(msg.Kind, msg.Tag, " (held until idle)", true) {
		ep.owed = true
		return
	}
	ep.lastBlocked = now
	n.deliverChecked(msg)
}

// blockedMessage is the push for a blocked window; event leads the body.
func blockedMessage(w fleet.Window, event string) Message {
	return Message{
		Title:  pushName(w),
		Body:   pushBody(event, w, pendingToolText(w)),
		URL:    windowURL(w.Session, w.WindowID),
		Tag:    w.Session + ":" + w.WindowID,
		Urgent: true,
		Kind:   "blocked",
	}
}

func (n *Notifier) fireReminderLocked(ep *episode, blockedFor time.Duration) {
	w := ep.win
	if !n.cfg.BlockedEnabled() || !n.allowedLocked(w, n.now()) {
		return
	}
	if n.laptopQuietLocked("reminder", w.Session+":"+w.WindowID, " (held until idle)", true) {
		ep.owed = true
		return
	}
	n.deliverChecked(Message{
		Title:  pushName(w),
		Body:   pushBody(fmt.Sprintf("Still blocked %d min", int(blockedFor.Minutes())), w, pendingToolText(w)),
		URL:    windowURL(w.Session, w.WindowID),
		Tag:    w.Session + ":" + w.WindowID,
		Urgent: true,
		Kind:   "reminder",
	})
}

// startDoneLocked fires the done push, or waits briefly for the PR when
// dispatch completion (which records it) is expected to run for this window.
func (n *Notifier) startDoneLocked(ep *episode, w fleet.Window, now time.Time) {
	if w.PRURL == "" && (w.Mode == "dispatch" || w.Mode == "adhoc") {
		ep.doneDeadline = now.Add(prGrace)
		return
	}
	n.sendDoneLocked(ep, w, now)
}

func (n *Notifier) sendDoneLocked(ep *episode, w fleet.Window, now time.Time) {
	ep.doneDeadline = time.Time{}
	if !n.cfg.DoneEnabled() || !n.allowedLocked(w, now) {
		return
	}
	if !ep.lastDone.IsZero() && now.Sub(ep.lastDone) < flapWindow {
		return
	}
	if n.laptopQuietLocked("done", w.Session+":"+w.WindowID, "", false) {
		return
	}
	ep.lastDone = now
	what, detail := "Finished", doneText(w)
	switch {
	case w.PRNumber > 0:
		what = fmt.Sprintf("PR #%d ready", w.PRNumber)
	case w.PRURL != "":
		what = "PR ready"
	}
	n.deliver(Message{
		Title: pushName(w),
		Body:  pushBody(what, w, detail),
		URL:   windowURL(w.Session, w.WindowID),
		Tag:   w.Session + ":" + w.WindowID,
		Kind:  "done",
	})
}

// allowedLocked applies muted projects and quiet hours.
func (n *Notifier) allowedLocked(w fleet.Window, now time.Time) bool {
	if slices.Contains(n.cfg.MutedProjects, w.Project) {
		return false
	}
	return !InQuietHours(n.cfg.QuietHours, now)
}

// pushName is a push's title: the window's row title (short title, manual or
// generated) when set, else its display name. It never carries the event, a
// duration or a tool, so repeat pushes for a window share it (the Tag already
// replaces them).
func pushName(w fleet.Window) string {
	if t := textutil.OneLine(w.Title); t != "" {
		return t
	}
	return fleet.DisplayName(w.Agent, "", w.WindowID)
}

// pushAgent is the agent the push names after the event: the bare agent name
// (instance suffix dropped), or "" when the title already is the display name.
func pushAgent(w fleet.Window) string {
	if textutil.OneLine(w.Title) == "" {
		return ""
	}
	name := fleet.DisplayName("", w.Agent, "")
	if name == "" {
		return ""
	}
	name, _, _ = strings.Cut(name, ":")
	name, _, _ = strings.Cut(name, "~")
	return name
}

// pushBodyBudget is the body's length cap in runes.
const pushBodyBudget = 120

// pushBody is the one-line body: "<event> · <agent> · <project>", then the
// specific text (the tool and its command, the last message's first
// sentence) cut at a word boundary to fit what is left of the budget. The
// body is never empty.
func pushBody(event string, w fleet.Window, detail string) string {
	parts := []string{event}
	if a := pushAgent(w); a != "" {
		parts = append(parts, a)
	}
	if w.Project != "" {
		parts = append(parts, w.Project)
	}
	head := strings.Join(parts, " · ")
	detail = textutil.OneLine(detail)
	if detail == "" {
		return fleet.TruncateWords(head, pushBodyBudget)
	}
	room := pushBodyBudget - len([]rune(head)) - len(" · ")
	if room < 30 {
		room = 30
	}
	return head + " · " + fleet.TruncateWords(detail, room)
}

// pendingToolText is what a blocked window asks for: "Bash: git push".
func pendingToolText(w fleet.Window) string {
	text := fleet.PendingLabel(w.PendingTool)
	if d := textutil.OneLine(w.PendingToolDetail); d != "" {
		if text != "" {
			text += ": "
		}
		text += d
	}
	return text
}

// doneText is the one-liner of what a finished window did: the first sentence
// of its recap when that is a real summary or its last message, never the
// task it was given (the title already says that).
func doneText(w fleet.Window) string {
	switch w.RecapSource {
	case "summary", "activity":
		return textutil.FirstSentence(w.Recap)
	}
	return ""
}

// InQuietHours reports whether t falls in spec, a local-time "HH:MM-HH:MM"
// range that may cross midnight (22:00-07:00). The start is inclusive, the end
// exclusive. An empty or malformed spec is never quiet. t's own location is
// used, so callers pass time.Now() for local time.
func InQuietHours(spec string, t time.Time) bool {
	start, end, ok := parseQuietHours(spec)
	if !ok {
		return false
	}
	m := t.Hour()*60 + t.Minute()
	switch {
	case start == end:
		return false
	case start < end:
		return m >= start && m < end
	default:
		return m >= start || m < end
	}
}

func parseQuietHours(spec string) (start, end int, ok bool) {
	from, to, found := strings.Cut(strings.TrimSpace(spec), "-")
	if !found {
		return 0, 0, false
	}
	s, err1 := time.Parse("15:04", strings.TrimSpace(from))
	e, err2 := time.Parse("15:04", strings.TrimSpace(to))
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return s.Hour()*60 + s.Minute(), e.Hour()*60 + e.Minute(), true
}

// runNotifier drives n from bus until ctx is done: bus events as they come
// and a one-second tick for reminders and PR grace deadlines.
func runNotifier(ctx context.Context, bus *fleetwatch.Bus, n *Notifier) {
	groups, sub := bus.Subscribe()
	defer sub.Close()
	n.Seed(groups)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-sub.C:
			n.Handle(ev)
		case <-tick.C:
			n.Tick()
		}
	}
}

// pushDispatcher delivers messages off the bus goroutine: Notifier.deliver
// only enqueues; one worker does the network I/O.
type pushDispatcher struct {
	sender *Sender
	ntfy   *Ntfy
	q      chan Message
	// muted, when set and true, drops messages for ntfy too (Sender checks
	// its own switch).
	muted func() bool
}

func newPushDispatcher(sender *Sender, ntfy *Ntfy) *pushDispatcher {
	return &pushDispatcher{sender: sender, ntfy: ntfy, q: make(chan Message, notifyBuffer)}
}

// enqueue never blocks; a full queue drops the message.
func (d *pushDispatcher) enqueue(m Message) {
	select {
	case d.q <- m:
	default:
		logging.Warn("serve: push queue full, dropping %s notification for %s", m.Kind, redactArtifactIDs(m.Tag))
	}
}

func (d *pushDispatcher) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-d.q:
			d.deliver(ctx, m)
		}
	}
}

// deliver sends one message over Web Push and, unless muted, ntfy.
func (d *pushDispatcher) deliver(ctx context.Context, m Message) {
	d.sender.Broadcast(ctx, m)
	if d.ntfy != nil && (d.muted == nil || !d.muted()) {
		if err := d.ntfy.Send(ctx, m); err != nil {
			logging.Warn("serve: %v", err)
		}
	}
}
