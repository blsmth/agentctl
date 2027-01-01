// Pure logic for the web app. No DOM, no fetch, no timers: everything here is
// a function of its arguments so it can be read and reasoned about on its own.

/** Attention order: lower sorts first. */
const RANK = { blocked: 0, working: 1, waiting: 1, attention: 2, done: 3, idle: 4 };

/**
 * effectiveState folds the done and attention flags into a single display
 * state (⏸ > ● > ! > ✓ > ○). turn_done (a window at a turn end) and
 * attention (it needs the human: win.attention is the reason) are display
 * only: neither is the dispatched win.done, which behavior-bearing code reads
 * directly.
 */
export function effectiveState(win) {
  if (win.state === "blocked") return "blocked";
  if (win.state === "working") return "working";
  if (win.attention) return "attention";
  if (win.done || win.turn_done) return "done";
  return "idle";
}

const ATTENTION_LABELS = { question: "asks you", errors: "stuck", message: "review verdict", approval: "missed approval", timeout: "timed out" };

/** attentionLabel is the short label of an attention reason ("asks you"); "needs you" when unknown. */
export function attentionLabel(reason) {
  return ATTENTION_LABELS[reason] ?? "needs you";
}

/** attentionLine is "asks you: Merge it?" for a window showing !, "" otherwise. */
export function attentionLine(win) {
  if (effectiveState(win) !== "attention") return "";
  const label = attentionLabel(win.attention);
  return win.attention_detail ? `${label}: ${win.attention_detail}` : label;
}

export function stateRank(state) {
  return state in RANK ? RANK[state] : RANK.idle;
}

/**
 * waitingIndex finds the windows that are waiting on sub-agents: idle or done
 * at the prompt while a direct child (win.parent === their window_id, as
 * treeRows matches, but across every group of the same machine) is working,
 * blocked or itself waiting. It returns Map<windowNode, child windows> for
 * waiting windows only (windowNode: window IDs repeat between hosts).
 * Computed as a least fixpoint, so a parent cycle of idle windows never
 * becomes waiting and the loop always ends.
 */
export function waitingIndex(groups) {
  const all = [];
  const byId = new Map();
  for (const g of groups ?? []) {
    for (const w of g.windows ?? []) {
      all.push(w);
      const id = windowNode(w);
      if (w.window_id && !byId.has(id)) byId.set(id, w);
    }
  }
  const byParent = new Map();
  for (const w of all) {
    if (!w.parent || !w.window_id || w.parent === w.window_id) continue;
    const p = parentNode(w);
    if (!byParent.has(p)) byParent.set(p, []);
    byParent.get(p).push(w);
  }
  const waiting = new Map();
  const active = (w) => {
    const s = effectiveState(w);
    return s === "working" || s === "blocked" || waiting.has(windowNode(w));
  };
  for (let changed = true; changed; ) {
    changed = false;
    for (const [id, kids] of byParent) {
      if (waiting.has(id)) continue;
      const parent = byId.get(id);
      if (!parent || !["idle", "done"].includes(effectiveState(parent))) continue;
      const live = kids.filter(active);
      if (live.length > 0) {
        waiting.set(id, live);
        changed = true;
      }
    }
  }
  return waiting;
}

/**
 * parentOf resolves win's dispatcher in the fleet feed (across every group
 * of win's machine, as waitingIndex matches). It returns null for no parent,
 * a self-parent or a parent that is not a live window in the feed, so
 * callers never draw a dead link. Window ids are unique per machine, so
 * cycles cannot make this loop.
 */
export function parentOf(groups, win) {
  if (!win || !win.parent || win.parent === win.window_id) return null;
  const want = parentNode(win);
  for (const g of groups ?? []) {
    for (const w of g.windows ?? []) if (windowNode(w) === want) return w;
  }
  return null;
}

/**
 * childrenOf lists win's direct live children (win.parent === win.window_id
 * on the same machine, the same definition as waitingIndex and treeRows,
 * across every group) in attention order. A window is never its own child.
 */
export function childrenOf(groups, win) {
  if (!win || !win.window_id) return [];
  const me = windowNode(win);
  const kids = [];
  for (const g of groups ?? []) {
    for (const w of g.windows ?? []) {
      if (w.parent && parentNode(w) === me && w.window_id && windowNode(w) !== me) kids.push(w);
    }
  }
  return sortWindows(kids);
}

/**
 * displayState is effectiveState plus "waiting". index is a waitingIndex;
 * without one, a window annotated by sortGroups (win.waiting_on) is used.
 */
export function displayState(win, index) {
  const s = effectiveState(win);
  if (s !== "idle" && s !== "done") return s;
  const kids = index ? index.get(windowNode(win)) : win.waiting_on;
  return kids && kids.length > 0 ? "waiting" : s;
}


/** waitingLabel is "waiting on 2 agents" / "waiting on 1 agent". */
export function waitingLabel(n) {
  return `waiting on ${n} agent${n === 1 ? "" : "s"}`;
}

/** sortWindows orders windows by attention, then by window index. */
export function sortWindows(windows) {
  return [...windows].sort(
    (a, b) =>
      stateRank(displayState(a)) - stateRank(displayState(b)) ||
      (a.window_index ?? 0) - (b.window_index ?? 0),
  );
}

/** rollup is the most urgent state among windows (idle when empty). */
export function rollup(windows) {
  let best = "idle";
  for (const w of windows) {
    const s = displayState(w);
    if (stateRank(s) < stateRank(best) || (s === "working" && best === "waiting")) best = s;
  }
  return best;
}

/**
 * sortGroups keeps the server's group order (the saved order shared with the
 * hub) and sorts the windows inside each group. Urgency shows through each
 * group's rollup styling and counts, not through its position.
 */
export function sortGroups(groups) {
  const waiting = waitingIndex(groups);
  return groups.map((g) => {
    const annotated = (g.windows ?? []).map((w) => (waiting.has(windowNode(w)) ? { ...w, waiting_on: waiting.get(windowNode(w)) } : w));
    const windows = sortWindows(annotated);
    return { ...g, windows, rollup: rollup(windows) };
  });
}

/** groupKeys lists the reorderable (keyed) groups' keys in display order. */
export function groupKeys(groups) {
  return groups.map((g) => g.key).filter((k) => typeof k === "string" && k !== "");
}

/** moveKey returns keys with key moved to index to (clamped); the input is untouched. */
export function moveKey(keys, key, to) {
  const from = keys.indexOf(key);
  if (from < 0) return [...keys];
  const out = keys.filter((k) => k !== key);
  out.splice(Math.max(0, Math.min(to, out.length)), 0, key);
  return out;
}

/**
 * applyGroupOrder reorders groups to follow order (keys); groups whose key is
 * not in it keep their relative order after the ordered ones.
 */
export function applyGroupOrder(groups, order) {
  if (!order || order.length === 0) return groups;
  const pos = new Map(order.map((k, i) => [k, i]));
  const rank = (g) => (pos.has(g.key) ? pos.get(g.key) : order.length);
  return groups.map((g, i) => ({ g, i })).sort((a, b) => rank(a.g) - rank(b.g) || a.i - b.i).map((d) => d.g);
}

/** sameOrder reports whether a and b list the keys they share in the same order. */
export function sameOrder(a, b) {
  const inB = new Set(b);
  const inA = new Set(a);
  const x = a.filter((k) => inB.has(k));
  const y = b.filter((k) => inA.has(k));
  return x.length === y.length && x.every((k, i) => k === y[i]);
}

/**
 * dropIndex is the slot a dragged group lands in: how many of the other
 * groups lie wholly above y. mids are the other groups' vertical midpoints in
 * display order.
 */
export function dropIndex(mids, y) {
  let n = 0;
  for (const m of mids) if (m < y) n++;
  return n;
}

/**
 * autoscrollDelta is the px to scroll per frame while dragging at pointer
 * height y in a viewport of height vh: negative near the top edge, positive
 * near the bottom, scaled up to max at the edge itself.
 */
export function autoscrollDelta(y, vh, edge = 80, max = 18) {
  if (y < edge) return -Math.ceil((max * (edge - Math.max(y, 0))) / edge);
  if (y > vh - edge) return Math.ceil((max * (Math.min(y, vh) - (vh - edge))) / edge);
  return 0;
}

/** GROUP_ORDER_PATH is the write route that saves the group order. */
export const GROUP_ORDER_PATH = "/v1/group-order";

/** buildGroupOrderRequest saves keys (the visible project groups, in order). */
export function buildGroupOrderRequest(keys) {
  return { method: "POST", path: GROUP_ORDER_PATH, body: { keys } };
}

export const SWEEP_PREVIEW_PATH = "/v1/sweep/preview";
export const SWEEP_PATH = "/v1/sweep";

/**
 * buildSweepRequest previews (preview=true) or applies a sweep of a group's
 * tmux session. includeBare (the "Full sweep" toggle) is only sent when on, so
 * the body stays what older servers expect when it is off.
 */
export function buildSweepRequest(session, preview, includeBare = false) {
  const body = includeBare ? { session, include_bare: true } : { session };
  return { method: "POST", path: preview ? SWEEP_PREVIEW_PATH : SWEEP_PATH, body };
}

/**
 * canSweep reports whether a group header offers sweep: the write feature is
 * on and the group is a project's tmux session (it has a project dir and is
 * not the hub). The server resolves the session against the fleet again.
 */
export function canSweep(group, features) {
  if (!group || !hasFeature(features, "write")) return false;
  // A paired host's group: sweeping is for that host's own phone.
  if (group.host) return false;
  return Boolean(group.session) && Boolean(group.dir) && group.session !== HUB_SESSION;
}

/**
 * sweepableCount is how many of a group's windows are finished (display state
 * done), the count the hub's "sweep N" button shows. Plain shells live in
 * group.shells, not windows, so they are never counted.
 */
export function sweepableCount(group) {
  return (group?.windows ?? []).filter((w) => effectiveState(w) === "done").length;
}

/** sweepCounts summarises the parts of a sweep report besides the closes. */
export function sweepCounts(report) {
  const parts = [];
  const attention = report?.attention?.length ?? 0;
  const progress = report?.in_progress?.length ?? 0;
  if (attention > 0) parts.push(`${attention} ${attention === 1 ? "needs" : "need"} attention`);
  if (progress > 0) parts.push(`${progress} in progress`);
  return parts.join(", ");
}

/**
 * sweepConfirm builds the confirm sheet for a sweep preview, or returns null
 * when there is nothing to close: { title, lines, confirmLabel }.
 */
export function sweepConfirm(report, project, fullSweep = false) {
  const closed = report?.closed ?? [];
  if (closed.length === 0) return null;
  const list = closed.map((r) => (r.detail ? `${r.name}  (${r.detail})` : r.name)).join("\n");
  const lines = [`Close ${closed.length} ${closed.length === 1 ? "window" : "windows"}:\n${list}`];
  const rest = sweepCounts(report);
  if (rest) lines.push(rest);
  return {
    title: `Sweep ${project || report.session}?`,
    lines,
    confirmLabel: `Close ${closed.length}`,
    toggle: { label: "Full sweep (also close finished interactive sessions)", value: fullSweep },
  };
}

/** nothingToSweep is the toast for a preview with no windows to close. */
export function nothingToSweep(report) {
  const rest = sweepCounts(report);
  return rest ? `Nothing to sweep (${rest})` : "Nothing to sweep";
}

/**
 * sweptMessage is the toast after an apply, from what actually closed (sweep
 * re-checks every window, so it can differ from the preview): { text, kind }.
 */
export function sweptMessage(report) {
  const closed = report?.closed ?? [];
  const failed = closed.filter((r) => (r.errors ?? []).length > 0);
  const ok = closed.length - failed.length;
  if (failed.length === 0) return { text: `Swept ${ok}`, kind: "info" };
  return { text: `Swept ${ok}; ${failed.length} failed: ${failed[0].name}: ${failed[0].errors.join("; ")}`, kind: "error" };
}

/**
 * runSweep is the sweep confirm flow, with its effects injected: send(req)
 * performs a request, confirm(sheet) resolves true to apply, false to cancel,
 * or { fullSweep: bool } when the user flipped the "Full sweep" toggle (the
 * preview is then re-run with the new value), toast(text, kind) reports.
 * Apply always uses the value of the preview the user confirmed. Returns
 * "applied", "cancelled", "nothing" or "failed".
 */
export async function runSweep(group, { send, confirm, toast, fullSweep = true }) {
  const project = group.project || group.session;
  for (;;) {
    let preview;
    try {
      preview = await send(buildSweepRequest(group.session, true, fullSweep));
    } catch (err) {
      toast(err?.message || "Sweep preview failed", "error");
      return "failed";
    }
    const sheet = sweepConfirm(preview, project, fullSweep);
    if (!sheet) {
      toast(nothingToSweep(preview), "info");
      return "nothing";
    }
    const answer = await confirm(sheet);
    if (answer && typeof answer === "object") {
      fullSweep = Boolean(answer.fullSweep);
      continue;
    }
    if (!answer) return "cancelled";
    let applied;
    try {
      applied = await send(buildSweepRequest(group.session, false, fullSweep));
    } catch (err) {
      toast(err?.message || "Sweep failed", "error");
      return "failed";
    }
    const msg = sweptMessage(applied);
    toast(msg.text, msg.kind);
    return "applied";
  }
}

/** LONG_PRESS_MS is how long a group header is held before a drag starts. */
export const LONG_PRESS_MS = 400;
/** LONG_PRESS_SLOP is the movement in px that turns a pending press into a scroll. */
export const LONG_PRESS_SLOP = 10;

/** DOUBLE_TAP_MS is the longest gap between two taps that count as a double tap. */
export const DOUBLE_TAP_MS = 300;
/** DOUBLE_TAP_SLOP is the most the second tap may land from the first, in px. */
export const DOUBLE_TAP_SLOP = 30;
/** TAP_MAX_MS is the longest a touch may last and still be a tap (not a long press). */
export const TAP_MAX_MS = 300;
/** TAP_SLOP is the most a finger may move during a tap, in px (more is a scroll). */
export const TAP_SLOP = 10;

/** isTap reports whether a touch from start {t,x,y} to end is a tap, not a press or scroll. */
export function isTap(start, end) {
  if (end.t - start.t > TAP_MAX_MS) return false;
  return Math.hypot(end.x - start.x, end.y - start.y) <= TAP_SLOP;
}

/** isDoubleTap reports whether tap {t,x,y} follows prev (or null) closely enough to pair with it. */
export function isDoubleTap(prev, tap) {
  if (!prev) return false;
  const dt = tap.t - prev.t;
  if (dt < 0 || dt > DOUBLE_TAP_MS) return false;
  return Math.hypot(tap.x - prev.x, tap.y - prev.y) <= DOUBLE_TAP_SLOP;
}

/** PANE_TAIL_LINES is the live poll's capture size; fewer lines means no scrollback. */
export const PANE_TAIL_LINES = 200;

/** paneLineCount counts the lines of captured pane text (a trailing newline adds none). */
export function paneLineCount(text) {
  if (!text) return 0;
  return text.replace(/\n$/, "").split("\n").length;
}

/** canLoadEarlier reports whether more scrollback may exist beyond the live tail. */
export function canLoadEarlier(tailText) {
  return paneLineCount(tailText) >= PANE_TAIL_LINES;
}

/** historyAddsLines reports whether a full-history capture holds more lines than the tail. */
export function historyAddsLines(tailText, fullText) {
  return paneLineCount(fullText) > paneLineCount(tailText);
}

/** isDispatched mirrors fleet.Meta.Dispatched: launched by another agent. */
export function isDispatched(win) {
  return Boolean(win.mode) && win.mode !== "bare";
}

/** isDetached mirrors fleet.Meta.Detached: dispatched with no recorded dispatcher (phone, cron). */
export function isDetached(win) {
  return Boolean(win.detached);
}

/** rowTitle names a fleet row: the agent, or "Claude" for a session started without one. */
export function rowTitle(win) {
  return win.agent || "Claude";
}

const HEADLINE_MAX = 80;
const RECAP_SOURCES = new Set(["summary", "task", "title"]);

/** hasRecap is true when the window carries a recap worth showing in place of raw activity. */
function hasRecap(win) {
  return Boolean(win.recap) && RECAP_SOURCES.has(win.recap_source);
}

/** firstClause is the first sentence of text, trimmed and capped at max characters. */
function firstClause(text, max) {
  const t = text.replace(/\s+/g, " ").trim();
  const m = /^(.+?[.!?])(\s|$)/.exec(t);
  let out = m ? m[1] : t;
  out = out.replace(/[.!?]+$/, "");
  return truncateWords(out, max);
}

/**
 * truncateWords caps text at max characters, cutting at a word boundary and
 * marking the cut with "…" (mirrors fleet.TruncateWords). Only a single word
 * longer than max (a long URL) is cut inside the word.
 */
export function truncateWords(text, max) {
  if (text.length <= max) return text;
  let head = text.slice(0, max - 1);
  if (text[max - 1] !== " ") {
    const i = head.lastIndexOf(" ");
    if (i > 0) head = head.slice(0, i);
  }
  return `${head.replace(/[\s,;:\-–—]+$/, "")}…`;
}

/**
 * rowHeadline is the short human title of a fleet row: the generated short
 * title of the recap when the server has one, else the ticket title for a
 * task dispatch, else the first sentence of the recap, else the agent name.
 */
export function rowHeadline(win) {
  if (win.title) return win.title;
  if (hasRecap(win)) {
    const text = win.recap_source === "task" ? win.recap.replace(/^#\d+\s+/, "") : win.recap;
    const line = firstClause(text, HEADLINE_MAX);
    if (line) return line;
  }
  return (win.label ?? "").trim() || rowTitle(win);
}

/** rowRole is the role label of a sub-agent row ("build", "fix", "review", ...; derived server-side), or "" for rows no agent dispatched. */
export function rowRole(win) {
  const k = typeof win.role === "string" ? win.role.trim() : "";
  return /^[a-z]{1,16}$/.test(k) ? k : "";
}

/** rowNick is the window's nick ("proud-raven"), or "" when it has none or the value is not a lowercase adjective-noun pair (a remote host's text is untrusted). */
export function rowNick(win) {
  const n = typeof win?.nick === "string" ? win.nick.trim() : "";
  return /^[a-z]{1,16}-[a-z]{1,16}$/.test(n) ? n : "";
}

/**
 * detailTitle is the h1 of the window detail and terminal screens: the
 * generated short title when there is one (with the agent name for the where
 * line, and the role label for a pill), else the agent name, else the window ID.
 * Recap sentences are never used here; the recap has its own line.
 */
export function detailTitle(win, windowId = "") {
  const agent = (win?.agent ?? "").trim();
  const title = typeof win?.title === "string" ? win.title.trim() : "";
  if (title) return { text: title, agent: agent.replace(/[:~]\d+$/, ""), role: rowRole(win) };
  const label = typeof win?.label === "string" ? win.label.trim() : "";
  return { text: label || agent || windowId, agent: "", role: "" };
}

/** agentChip is the agent name (no :N suffix) shown as a muted chip, or "" when it is the headline already. */
export function agentChip(win) {
  const name = (win.agent ?? "").replace(/[:~]\d+$/, "");
  if (!name || rowHeadline(win) === rowTitle(win) || rowHeadline(win) === (win.label ?? "").trim()) return "";
  return name;
}

/**
 * rowDetailLine is the second line: why the window needs the human (a !
 * row), else the full recap, else the activity line, else "". A recap that is the headline itself (a generated title standing in
 * for a missing recap) is not repeated. A task recap is already the headline and #issue chip, so it falls
 * through to the activity line.
 */
export function rowDetailLine(win) {
  const attn = attentionLine(win);
  if (attn) return attn;
  if (hasRecap(win) && win.recap_source !== "task" && win.recap !== rowHeadline(win)) return win.recap;
  return win.activity ?? "";
}

/**
 * rowTags are the identifiers worth showing on a fleet row: the issue being
 * worked and the PR it produced. Window IDs, launch modes and generated branch
 * names are internal and stay in the detail view.
 */
export function rowTags(win) {
  const tags = [];
  if (win.issue > 0) tags.push(`#${win.issue}`);
  const pr = prChip(win);
  if (pr) tags.push(pr);
  return tags;
}

/** prChip is "PR #N" (or "PR" when only a URL without a number is known), or "". */
function prChip(win) {
  const pr = win.pr_number > 0 ? win.pr_number : Number(/\/pull\/(\d+)/.exec(win.pr_url ?? "")?.[1] ?? 0);
  if (pr > 0) return `PR #${pr}`;
  return win.pr_url ? "PR" : "";
}

/** DEFAULT_BACKENDS are backend names that mean plain Claude; no chip is shown for them. */
const DEFAULT_BACKENDS = new Set(["", "anthropic", "claude", "default"]);

/**
 * rowChips is the ordered chip list for a fleet row's last line, as
 * {kind, text}: host (a paired host's window), PR, #issue, agent, model,
 * backend, scheduled, handle. Empty when the
 * window has nothing worth showing.
 */
export function rowChips(win) {
  const chips = [];
  const pr = prChip(win);
  if (pr) chips.push({ kind: "pr", text: pr });
  if (win.issue > 0) chips.push({ kind: "issue", text: `#${win.issue}` });
  const agent = agentChip(win);
  if (agent) chips.push({ kind: "agent-chip", text: agent });
  const model = shortModel(win.model);
  if (model) chips.push({ kind: "model-chip", text: model });
  const backend = (win.backend ?? "").trim();
  if (!DEFAULT_BACKENDS.has(backend.toLowerCase())) chips.push({ kind: "backend-chip", text: backend });
  const sched = scheduledChip(win);
  if (sched) chips.push({ kind: "sched-chip", text: sched });
  const handle = (win.handle ?? "").trim();
  if (handle) chips.push({ kind: "handle-chip", text: handle });
  return chips;
}

/** kindLabel is "task" for a window another agent started, "session" for one a person (or the phone/cron) started. */
export function kindLabel(win) {
  return isDispatched(win) && !isDetached(win) ? "task" : "session";
}

/**
 * bucketLabel heads the tasks whose recorded dispatcher is not in this group:
 * it was closed, or lives in another project. Detached windows (no recorded
 * dispatcher) are never bucketed there. The "scheduled" bucket heads the
 * windows `agentctl cron` launched that have no usable parent.
 */
export function bucketLabel(count, kind = "dispatched") {
  if (kind === "scheduled") return `Scheduled jobs (${count})`;
  return `Tasks from other sessions (${count})`;
}

/** isScheduled reports whether `agentctl cron` launched the window. */
export function isScheduled(win) {
  return Boolean(win.scheduled_by);
}

/** scheduledChip is the "⏲ job" chip of a cron-launched row, or "". */
export function scheduledChip(win) {
  return isScheduled(win) ? `⏲ ${win.scheduled_by}` : "";
}

const WEEKDAYS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

/**
 * scheduledLine is the window view's provenance line for a cron run:
 * "Scheduled run: nightly-triage, fired Wed 18 Nov 07:00", in the device's
 * time zone; the time is left off when unknown. "" for other windows.
 */
export function scheduledLine(win) {
  if (!isScheduled(win)) return "";
  const at = win.scheduled_at ? new Date(win.scheduled_at) : null;
  if (!at || Number.isNaN(at.getTime())) return `Scheduled run: ${win.scheduled_by}`;
  const pad = (n) => String(n).padStart(2, "0");
  const when = `${WEEKDAYS[at.getDay()]} ${at.getDate()} ${MONTHS[at.getMonth()]} ${pad(at.getHours())}:${pad(at.getMinutes())}`;
  return `Scheduled run: ${win.scheduled_by}, fired ${when}`;
}

/**
 * treeLines describes the connector lines for a tree entry as data: `through`
 * has one boolean per ancestor level (true = that ancestor has later siblings,
 * so its vertical continues through this row) and `last` says whether the
 * row's own elbow ends here (└) or continues (├).
 */
export function treeLines(entry) {
  if (entry.depth === 0) return { through: [], last: false };
  return { through: entry.ancestorsLast.map((l) => !l), last: Boolean(entry.last) };
}

/**
 * treeRows flattens one group's windows into display order. It ports
 * internal/tui/fleet_tree.go treeRows (shared cases: internal/tui/testdata/
 * tree_cases.json). A window nests under win.parent when that is another
 * window of the group (and not itself). Windows that are not dispatched or are
 * detached (no recorded dispatcher) and have no such parent are roots.
 * Dispatched windows whose recorded parent is unusable, plus windows
 * stuck in a parent cycle, go under a trailing {label, bucket:true,
 * kind:"dispatched"} entry; cron windows with no usable parent go under a
 * {kind:"scheduled"} bucket after it.
 * Roots and children are in attention order; every window is emitted once.
 * Entries are {win, depth, last, ancestorsLast[]} or {label, bucket:true, kind, count, depth:0}.
 */
export function treeRows(windows) {
  const rows = sortWindows(windows);
  const idx = new Map();
  rows.forEach((r, i) => {
    if (r.window_id && !idx.has(r.window_id)) idx.set(r.window_id, i);
  });
  const children = rows.map(() => []);
  const hasParent = rows.map(() => false);
  rows.forEach((r, i) => {
    if (!r.parent || !idx.has(r.parent)) return;
    const p = idx.get(r.parent);
    if (p === i) return;
    hasParent[i] = true;
    children[p].push(i);
  });

  const visited = rows.map(() => false);
  const out = [];
  const walk = (i, depth, ancestorsLast, last) => {
    visited[i] = true;
    out.push({ win: rows[i], depth, last, ancestorsLast });
    const kids = children[i].filter((c) => !visited[c]);
    const childAnc = depth > 0 ? [...ancestorsLast, last] : ancestorsLast;
    for (let n = 0; n < kids.length; n++) {
      if (visited[kids[n]]) continue; // reached via an earlier sibling's subtree
      walk(kids[n], depth + 1, childAnc, n === kids.length - 1);
    }
  };

  // Windows `agentctl cron` launched have no starting session; those without
  // a usable parent get their own "scheduled" bucket.
  const schedRoot = (i) => !hasParent[i] && isScheduled(rows[i]);
  // schedTree marks scheduled roots and everything below them, so the
  // dispatched bucket's cycle pass leaves their subtrees alone.
  const schedTree = rows.map(() => false);
  const mark = (i) => {
    if (schedTree[i]) return;
    schedTree[i] = true;
    children[i].forEach(mark);
  };
  rows.forEach((_, i) => schedRoot(i) && mark(i));

  rows.forEach((r, i) => {
    if ((!isDispatched(r) || isDetached(r)) && !hasParent[i] && !schedRoot(i)) walk(i, 0, [], true);
  });

  // bucket appends a header plus every unvisited window pick selects (two
  // passes): walk every top-level entry as non-last, then fix up the final one.
  const bucket = (kind, pick) => {
    const head = out.length;
    out.push({ bucket: true, kind, depth: 0 });
    let lastTop = -1;
    for (let pass = 0; pass < 2; pass++) {
      rows.forEach((r, i) => {
        if (visited[i] || !pick(i, pass)) return;
        lastTop = out.length;
        walk(i, 1, [], false);
      });
    }
    if (lastTop < 0) {
      out.length = head;
      return;
    }
    out[lastTop].last = true;
    for (let j = lastTop + 1; j < out.length; j++) out[j].ancestorsLast[0] = true;
    out[head].count = out.length - head - 1;
    out[head].label = `${kind} (${out[head].count})`;
  };
  // Dispatched windows with no usable parent, then cycles; scheduled
  // subtrees are kept for their own bucket.
  bucket("dispatched", (i, pass) => !schedTree[i] && (pass === 1 || (!hasParent[i] && isDispatched(rows[i]) && !isDetached(rows[i]))));
  bucket("scheduled", (i, pass) => pass === 0 && schedRoot(i));
  return out;
}

/** descendants returns the entries nested under entries[i] (consecutive deeper entries). */
export function descendants(entries, i) {
  const d = entries[i].depth;
  const out = [];
  for (let j = i + 1; j < entries.length && entries[j].depth > d; j++) out.push(entries[j]);
  return out;
}

/** collapseKey identifies a collapsible entry: window, or the group's bucket. */
export function collapseKey(session, entry) {
  if (!entry.bucket) return `${session}\u0000${entry.win.window_id}`;
  return `${session}\u0000${entry.kind === "scheduled" ? "bucket:scheduled" : "bucket"}`;
}

/**
 * groupKey is the collapse key of a whole project group. Window IDs start
 * with "@", so it never collides with a collapseKey.
 */
export function groupKey(session) {
  return `${session}\u0000group`;
}

/**
 * groupCounts tallies a group's windows by display state in attention order,
 * omitting empty states: what a folded project header shows (as on the hub).
 */
export function groupCounts(windows) {
  const n = Object.fromEntries(Object.keys(RANK).map((k) => [k, 0]));
  for (const w of windows) n[displayState(w)]++;
  return Object.keys(RANK)
    .filter((s) => n[s] > 0)
    .map((state) => ({ state, n: n[state] }));
}

/** visibleTree drops the entries hidden under a collapsed entry. */
export function visibleTree(entries, session, collapsed) {
  const out = [];
  let skipBelow = Infinity;
  for (const e of entries) {
    if (e.depth > skipBelow) continue;
    skipBelow = Infinity;
    out.push(e);
    if (collapsed.has(collapseKey(session, e)) && descendantsOf(entries, e).length > 0) skipBelow = e.depth;
  }
  return out;
}

function descendantsOf(entries, e) {
  return descendants(entries, entries.indexOf(e));
}

/** formatSince renders "time in state": "12s", "5m", "2h 05m", "3d". */
export function formatSince(iso, nowMs) {
  if (!iso) return "";
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return "";
  const s = Math.max(0, Math.floor((nowMs - t) / 1000));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ${String(m % 60).padStart(2, "0")}m`;
  return `${Math.floor(h / 24)}d`;
}

/** formatClock renders a timestamp (ms) as local HH:MM. */
export function formatClock(ms) {
  const d = new Date(ms);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

/** windowKey identifies a window across sessions. */
export function windowKey(win) {
  return `${win.session}\u0000${win.window_id}`;
}

/** handleHash is the app route of a session handle; the server resolves it. */
export function handleHash(handle) {
  return `#/s/${encodeURIComponent(handle)}`;
}

/** handleApiPath is the API path that resolves a handle (or a full session ID). */
export function handleApiPath(handle) {
  return `/v1/handles/${encodeURIComponent(handle)}`;
}

/** windowWho is "label (handle)" for a fleet window, or whichever part it has. */
export function windowWho(win) {
  const label = (win?.label ?? "").trim();
  const handle = (win?.handle ?? "").trim();
  if (label && handle) return `${label} (${handle})`;
  return label || handle;
}

/**
 * handleOutcome says what to show for a resolved handle: { go } is the hash
 * to open (a live window), { message } is text for a closed or unknown
 * session. res is the parsed body, err the thrown ApiError ({status, body}).
 */
export function handleOutcome(handle, res, err) {
  if (res) {
    if (res.live && res.session && res.window_id) return { go: windowHash(res.session, res.window_id) };
    const name = windowWho({ label: res.label, handle: res.handle });
    if (!res.closed) return { message: `${name || handle} is not running in any window right now.` };
    const when = res.closed_at ? ` (closed ${res.closed_at.slice(0, 16).replace("T", " ")} UTC)` : "";
    return { message: `${name || handle} is closed${when}. Resume it with: agentctl resume ${res.handle || handle}` };
  }
  if (err?.status === 409) return { message: err.message };
  if (err?.status === 404) return { message: `No session ${handle}. It may be older than 90 days.` };
  return { message: `Could not look up ${handle}.` };
}

// --- Paired remote hosts ------------------------------------------------------
//
// The laptop merges its paired hosts' groups into the fleet (group.host and
// window.host set) and proxies their windows under /v1/hosts/{host}/. On the
// phone a remote window's session is host-qualified, "homelab:agentctl-shop":
// tmux session names never contain ":", so the prefix always means a host,
// and routes (#/w/homelab:agentctl-shop/@12), window keys and API paths all
// follow from it.

const HOST_NAME_RE = /^[a-z][a-z0-9-]{0,30}$/;

/** splitHostSession splits a host-qualified session into {host, session}; host is "" for this machine's. */
export function splitHostSession(session) {
  const s = String(session ?? "");
  const i = s.indexOf(":");
  if (i <= 0) return { host: "", session: s };
  const host = s.slice(0, i);
  if (!HOST_NAME_RE.test(host)) return { host: "", session: s };
  return { host, session: s.slice(i + 1) };
}

/** hostSession is the session as the phone names it: "host:session" for a remote one. */
export function hostSession(host, session) {
  return host ? `${host}:${session}` : session;
}

/**
 * qualifyFleet returns a fleet body with every remote group's and window's
 * session host-qualified, so the rest of the app tells a laptop
 * "agentctl-shop" from homelab's. Local groups are untouched.
 */
export function qualifyFleet(body) {
  if (!body || !Array.isArray(body.groups)) return body;
  const groups = body.groups.map((g) => {
    if (!g.host) return g;
    const session = hostSession(g.host, g.session);
    return { ...g, session, windows: (g.windows ?? []).map((w) => ({ ...w, host: g.host, session })) };
  });
  return { ...body, groups };
}

/**
 * qualifyWindow stamps a window detail fetched through a host-qualified
 * session with its host, as the fleet feed's copy has.
 */
export function qualifyWindow(win, session) {
  const { host } = splitHostSession(session);
  return host && win ? { ...win, host, session } : win;
}

/** isRemoteSession reports whether a session names a paired host's window. */
export function isRemoteSession(session) {
  return splitHostSession(session).host !== "";
}

/**
 * hostStateText says why a remote group's rows may be old ("" while its
 * host is live): "offline for 5m", "access revoked", "not updating".
 */
export function hostStateText(hs, nowMs = Date.now()) {
  if (!hs) return "";
  if (hs.revoked) return "access revoked";
  if (!hs.connected) {
    const ago = hs.since ? formatSince(hs.since, nowMs) : "";
    return ago ? `offline for ${ago}` : "offline";
  }
  return "not updating";
}

/** windowNode identifies a window across machines: window IDs repeat between hosts. */
export function windowNode(win) {
  return win?.host ? `${win.host}:${win.window_id}` : (win?.window_id ?? "");
}

/** parentNode is the windowNode of win's dispatcher ("" for none); a parent is on the same machine. */
function parentNode(win) {
  if (!win?.parent) return "";
  return win.host ? `${win.host}:${win.parent}` : win.parent;
}

/**
 * windowApiPath is the API path for a window; tmux ids like "@523" are
 * escaped. A host-qualified session gives the laptop's proxy path.
 */
export function windowApiPath(session, windowId) {
  const { host, session: s } = splitHostSession(session);
  const path = `/sessions/${encodeURIComponent(s)}/windows/${encodeURIComponent(windowId)}`;
  return host ? `/v1/hosts/${encodeURIComponent(host)}${path}` : `/v1${path}`;
}

/** windowDetailPath is the GET path of a window's detail (the proxy's is …/detail). */
export function windowDetailPath(session, windowId) {
  const base = windowApiPath(session, windowId);
  return isRemoteSession(session) ? `${base}/detail` : base;
}

/** windowHash is the app route for a window. */
export function windowHash(session, windowId) {
  return `#/w/${encodeURIComponent(session)}/${encodeURIComponent(windowId)}`;
}

/**
 * dispatchHash is the Dispatch route with a project dir preselected. context,
 * when non-empty, rides in a hash query (client-only, never sent to the
 * server): the Dispatch screen appends it to the prompt box.
 */
export function dispatchHash(dir, context = "") {
  const base = dir ? `#/dispatch/${encodeURIComponent(dir)}` : "#/dispatch";
  return context ? `${base}?context=${encodeURIComponent(context)}` : base;
}

/** terminalHash is the app route for a window's live terminal. */
export function terminalHash(session, windowId) {
  return `#/t/${encodeURIComponent(session)}/${encodeURIComponent(windowId)}`;
}

/** terminalSocketUrl is the WebSocket URL of a window's live terminal on this origin. */
export function terminalSocketUrl(loc, session, windowId) {
  const scheme = loc.protocol === "https:" ? "wss:" : "ws:";
  return `${scheme}//${loc.host}${windowApiPath(session, windowId)}/terminal`;
}

/** parseRoute turns location.hash into {name, ...params}. */
export function parseRoute(hash) {
  const [path, query = ""] = (hash || "").split("?", 2);
  const parts = path.replace(/^#\/?/, "").split("/").filter(Boolean);
  if (parts[0] === "artifacts") return parseArtifactsRoute(parts.slice(1), query);
  try {
    if (parts[0] === "w" && parts.length >= 3) {
      return { name: "window", session: decodeURIComponent(parts[1]), windowId: decodeURIComponent(parts[2]) };
    }
    if (parts[0] === "s" && parts.length >= 2) {
      return { name: "handle", handle: decodeURIComponent(parts[1]) };
    }
    if (parts[0] === "t" && parts.length >= 3) {
      return { name: "terminal", session: decodeURIComponent(parts[1]), windowId: decodeURIComponent(parts[2]) };
    }
  } catch {
    return { name: "fleet" };
  }
  if (parts[0] === "approvals") {
    let id = "";
    try {
      id = parts[1] ? decodeURIComponent(parts[1]) : "";
    } catch {
      id = "";
    }
    return { name: "approvals", id };
  }
  if (parts[0] === "dispatch") {
    const route = { name: "dispatch" };
    try {
      if (parts.length >= 2) route.dir = decodeURIComponent(parts[1]);
    } catch {
      /* a malformed dir is no preselection */
    }
    const context = new URLSearchParams(query).get("context");
    if (context) route.context = context;
    return route;
  }
  if (parts[0] === "schedules") return parseSchedulesRoute(parts.slice(1));
  if (parts[0] === "settings") return { name: "settings" };
  if (parts[0] === "host") return { name: "host" };
  return { name: "fleet" };
}

export function hasFeature(features, name) {
  return Array.isArray(features) && features.includes(name);
}

/**
 * buildAnswerRequest builds the request that answers a dialog. It always sends
 * the hash of the dialog the user was shown, so the server can refuse (409)
 * when the pane has moved on. key is an option key or "esc".
 */
export function buildAnswerRequest(session, windowId, dialog, key, selected) {
  if (!dialog || !dialog.hash) throw new Error("no dialog to answer");
  const path = `${windowApiPath(session, windowId)}/answer`;
  if (isTrustDialog(dialog)) {
    // Esc on the trust dialog exits Claude Code: only its two rows answer it.
    if ((key !== TRUST_KEY_TRUST && key !== TRUST_KEY_EXIT) || !(dialog.options ?? []).some((o) => o.key === key)) {
      throw new Error("the folder-trust dialog is answered with Trust folder or Exit session");
    }
    return { method: "POST", path, body: { key, dialog_hash: dialog.hash } };
  }
  if (key === "submit") {
    if (!dialog.multi || !dialog.submit) throw new Error("this question cannot be submitted from here");
    return { method: "POST", path, body: { key, dialog_hash: dialog.hash, select: [...(selected ?? [])] } };
  }
  if (dialog.multi && key !== "esc") throw new Error("multi-select: tick boxes, then submit");
  const valid = key === "esc" || (dialog.options ?? []).some((o) => o.key === key);
  if (!valid) throw new Error(`key ${key} is not an option of this dialog`);
  return { method: "POST", path, body: { key, dialog_hash: dialog.hash } };
}

/** TRUST_KEY_TRUST and TRUST_KEY_EXIT are the folder-trust dialog's answer keys (panestate.TrustKey*). */
export const TRUST_KEY_TRUST = "trust";
export const TRUST_KEY_EXIT = "exit";
/** TRUST_TITLE and TRUST_EXPLAIN head and explain the folder-trust card. */
export const TRUST_TITLE = "Trust this folder?";
export const TRUST_EXPLAIN = "Claude Code can read, edit and run files here, and loads its .claude settings";

/** isTrustDialog reports whether a pane's dialog is Claude Code's folder-trust dialog. */
export function isTrustDialog(dialog) {
  return dialog?.kind === "trust";
}

/**
 * isTrustBlocked reports whether a fleet row is a window stopped on the
 * folder-trust dialog (windowstate PendingTrust); its pending detail is the folder.
 */
export function isTrustBlocked(win) {
  return win?.state === "blocked" && win?.pending_tool === "trust";
}

/** trustFolder is the folder a trust dialog (or a trust-blocked row) names, "" when unknown. */
export function trustFolder(dialogOrWin) {
  return (dialogOrWin?.folder ?? dialogOrWin?.pending_tool_detail ?? "").trim();
}

/** trustExitConfirm is the confirm sheet before answering "No, exit". */
export function trustExitConfirm(folder) {
  return {
    title: "Exit this session?",
    lines: [folder ? `Claude Code exits without trusting ${folder}. The session ends.` : "Claude Code exits without trusting the folder. The session ends."],
    confirmLabel: "Exit session",
    danger: true,
  };
}

/**
 * trustDialogOf returns pane's folder-trust dialog, or throws when the pane
 * no longer shows one (answered on the laptop, or Claude Code exited). A row
 * answers from the fleet list by fetching the pane first, so the hash it
 * sends is one the server can verify; when folder is given the dialog must
 * name it.
 */
export function trustDialogOf(pane, folder = "") {
  const d = pane?.dialog;
  if (!pane || pane.verdict !== "awaiting_input" || !isTrustDialog(d)) throw new Error("the folder-trust prompt is no longer showing");
  if (folder && d.folder && d.folder !== folder) throw new Error("the window asks about a different folder now; open it to check");
  return d;
}

/**
 * checkboxChoices lists the tickable options of a multi-select dialog:
 * [{key, label, checked}], with the "[ ]"/"[x]" marker stripped from the label
 * and the free-text "Type something" row left out (it needs the terminal).
 */
export function checkboxChoices(dialog) {
  const out = [];
  for (const o of dialog?.options ?? []) {
    const m = /^\[(.)\]\s+(.*)$/.exec(o.label ?? "");
    if (!m || /^Type something/i.test(m[2])) continue;
    out.push({ key: o.key, label: m[2], checked: m[1] !== " " });
  }
  return out;
}

/** MAX_IMAGES: the most images one message carries (the server enforces the same). */
export const MAX_IMAGES = 4;
/** MAX_IMAGE_BYTES: the largest image the server accepts. */
export const MAX_IMAGE_BYTES = 10 * 1024 * 1024;

/** messageBody is the JSON body of a reply or queue: text, plus uploaded image IDs when there are any. */
function messageBody(text, images) {
  return images && images.length ? { text, images } : { text };
}

/** buildReplyRequest builds POST …/reply. images are IDs returned by an upload. */
export function buildReplyRequest(session, windowId, text, images) {
  return { method: "POST", path: `${windowApiPath(session, windowId)}/reply`, body: messageBody(text, images) };
}

/** buildUploadPath is the POST …/upload path of a window. */
export function buildUploadPath(session, windowId) {
  return `${windowApiPath(session, windowId)}/upload`;
}

/**
 * checkAttachment reports why a picked file cannot be attached ("" when it can):
 * images only, within the size cap, and within the per-message count.
 */
export function checkAttachment(file, count) {
  if (count >= MAX_IMAGES) return `At most ${MAX_IMAGES} images per message.`;
  if (!/^image\/(png|jpe?g|gif|webp)$/i.test(file.type ?? "")) return `${file.name || "File"} is not a png, jpeg, gif or webp image.`;
  if (file.size > MAX_IMAGE_BYTES) return `${file.name || "Image"} is larger than ${MAX_IMAGE_BYTES >> 20} MB.`;
  return "";
}

/**
 * pastedImages returns the image files on a clipboard-like object
 * ({files, items, getData}), taken from files, falling back to items (browsers
 * expose the same file through both). Non-image files are ignored.
 */
export function pastedImages(clip) {
  const isImg = (t) => /^image\//i.test(t ?? "");
  // files first; items only as a fallback, since Chromium returns a fresh
  // File from getAsFile() that is never identical to the one in files.
  const fromFiles = [...(clip?.files ?? [])].filter((f) => isImg(f.type));
  if (fromFiles.length) return fromFiles;
  return [...(clip?.items ?? [])]
    .filter((it) => it.kind === "file" && isImg(it.type))
    .map((it) => it.getAsFile?.())
    .filter(Boolean);
}

/** pasteHasText reports whether a clipboard-like object carries plain text. */
export function pasteHasText(clip) {
  return Boolean(clip?.getData?.("text/plain"));
}

/** imageExt maps an image MIME type to a file extension. */
export function imageExt(type) {
  const t = String(type ?? "").toLowerCase().replace(/^image\//, "");
  return t === "jpeg" ? "jpg" : /^[a-z0-9]+$/.test(t) ? t : "png";
}

/**
 * buildDispatchRequest builds POST /v1/dispatch. choice is the optional
 * {backend, model, effort} picked from launch options; empty fields are left
 * out so the server keeps the agent's own configuration. images are IDs from
 * POST /v1/dispatch/upload for the same project. instructions is optional
 * text for the agent's system prompt; it is trimmed and omitted when empty.
 * skipReview adds skip_review only when true (orchestrator launches run as if
 * pr_review were off).
 */
export function buildDispatchRequest(agent, projectDir, prompt, choice = {}, images = [], instructions = "", skipReview = false, template = "") {
  const body = { agent, project_dir: projectDir, prompt };
  const extra = (instructions ?? "").trim();
  if (extra) body.instructions = extra;
  if (skipReview === true) body.skip_review = true;
  if (template) body.template = template;
  if (images.length) body.images = images;
  for (const k of ["harness", "backend", "model", "effort"]) if (choice[k]) body[k] = choice[k];
  return { method: "POST", path: "/v1/dispatch", body };
}

/** templatesPath is GET /v1/templates for a project dir ("" = global only). */
export function templatesPath(dir) {
  return dir ? `/v1/templates?dir=${encodeURIComponent(dir)}` : "/v1/templates";
}

/** templateLabel is a template picker row: its name, then its description. */
export function templateLabel(t) {
  return t.description ? `${t.name} · ${t.description}` : t.name;
}

/**
 * templateFill is what choosing template t sets on the dispatch sheet: the
 * prompt always, the agent only when it is one of agentNames, the project
 * only when t.dir is one of projects (by dir), and the model and effort
 * (preset for the launch picker) when set. Nothing else is touched, and
 * every value stays editable.
 */
export function templateFill(t, projects, agentNames) {
  const out = { prompt: t.prompt ?? "", preset: {} };
  if (t.agent && agentNames.includes(t.agent)) out.agent = t.agent;
  if (t.dir && projects.some((p) => p.dir === t.dir)) out.project = t.dir;
  if (t.model) out.preset.model = t.model;
  if (t.effort) out.preset.effort = t.effort;
  return out;
}

/** buildShellRequest builds POST /v1/shell: a plain shell in the project's session. */
export function buildShellRequest(projectDir) {
  return { method: "POST", path: "/v1/shell", body: { project_dir: projectDir } };
}

/**
 * shellRows lists a group's plain shell windows for the fleet list, in server
 * order, each with the label to show: "$ shell", plus the work dir's basename
 * when it differs from the project's. Empty unless the server can open shells
 * (the feature flag) and never for the hub session.
 */
export function shellRows(group, features) {
  if (!group || !canShell(features) || group.session === HUB_SESSION) return [];
  return (group.shells ?? [])
    .filter((s) => s && s.window_id)
    .map((s) => {
      const base = shellDirName(s.dir);
      const same = !s.dir || s.dir === group.dir || base === "" || base === shellDirName(group.dir);
      return { session: group.session, window_id: s.window_id, label: same ? "$ shell" : `$ shell · ${base}` };
    });
}

/** shellDirName is the last path segment of dir ("" for an empty or root path). */
export function shellDirName(dir) {
  return String(dir ?? "").replace(/\/+$/, "").split("/").pop() ?? "";
}

/** shellApiPath is the close route of a shell window. */
export function shellApiPath(session, windowId) {
  return `/v1/sessions/${encodeURIComponent(session)}/shells/${encodeURIComponent(windowId)}/close`;
}

/** canShell reports whether the "+" sheet may offer Shell (the server advertises it). */
export function canShell(features) {
  return hasFeature(features, "write") && hasFeature(features, "shell");
}

/** launchOptionsPath is GET /v1/launch-options for an agent in a project. */
export function launchOptionsPath(agent, projectDir) {
  return `/v1/launch-options?agent=${encodeURIComponent(agent)}&project_dir=${encodeURIComponent(projectDir)}`;
}

/**
 * modelPicker describes the model control for a backend of a launch-options
 * body: a select of choices, or a free-text field (with the default prefilled)
 * when the server could not list the backend's models.
 */
export function modelPicker(opts, backend) {
  const m = opts?.models?.[backend];
  const choices = m?.models ?? [];
  const def = choices.find((c) => c.default)?.value ?? choices[0]?.value ?? "";
  return { freeText: Boolean(m?.model_list_error), choices, def, error: m?.model_list_error ?? "" };
}

/**
 * harnessEntry is the launch-options entry of a harness ({name, default,
 * installed, note, backends, models}), or null when the server lists none
 * (an older serve) or not that one.
 */
export function harnessEntry(opts, name) {
  return (opts?.harnesses ?? []).find((x) => x.name === name) ?? null;
}

/**
 * harnessAriaLabel names a Harness chip for screen readers: the chip's text
 * only shows a ★ on the agent's default and nothing for an uninstalled one.
 */
export function harnessAriaLabel(name, isDefault, installed) {
  return [name, isDefault ? "default" : "", installed ? "" : "not installed"].filter(Boolean).join(", ");
}

/**
 * harnessHasBackends reports whether the backend choice applies on a harness:
 * false only when the server says so (codex uses its own login).
 */
export function harnessHasBackends(opts, name) {
  return harnessEntry(opts, name)?.backends !== false;
}

/**
 * modelPickerFor is modelPicker for a harness: a harness without backends
 * offers its own model list (no Claude aliases on codex); the others the
 * backend's.
 */
export function modelPickerFor(opts, harness, backend) {
  const e = harnessEntry(opts, harness);
  if (e && e.backends === false) {
    const choices = e.models ?? [];
    const def = choices.find((c) => c.default)?.value ?? choices[0]?.value ?? "";
    return { freeText: false, choices, def, error: "" };
  }
  return modelPicker(opts, backend);
}

/**
 * presetModel is the model a launch picker starts from when a preset (a
 * template's model) is applied on harness/backend. On a harness without
 * backends (codex), a model its list does not offer (a template's "opus")
 * falls back to that list's default, since the server refuses a Claude model
 * there. Elsewhere the preset is kept: the server accepts Anthropic ids that
 * the list may not show.
 */
export function presetModel(opts, harness, backend, model) {
  const mp = modelPickerFor(opts, harness, backend);
  if (!model) return mp.def;
  if (harnessHasBackends(opts, harness) || mp.freeText) return model;
  return mp.choices.some((c) => c.value === model) ? model : mp.def;
}

/**
 * launchRequestChoice is the launch part of a dispatch body for a picker
 * choice: harness only when it differs from the agent's own (so picking claude
 * for a codex agent is sent as "claude"), and no backend on a harness where it
 * does not apply.
 */
export function launchRequestChoice(choice, opts) {
  const out = {};
  const def = opts?.defaults?.harness ?? "";
  if (choice.harness && def && choice.harness !== def) out.harness = choice.harness;
  for (const k of ["backend", "model", "effort"]) if (choice[k]) out[k] = choice[k];
  if (!harnessHasBackends(opts, choice.harness || def)) delete out.backend;
  return out;
}

/** choiceLabel is the option text of a model choice: value, note, default mark. */
export function choiceLabel(c) {
  return `${c.value}${c.note ? ` (${c.note})` : ""}${c.default ? " \u2605 default" : ""}`;
}

/** DISPATCH_UPLOAD_PATH is the POST path that stores a dispatch's images. */
export const DISPATCH_UPLOAD_PATH = "/v1/dispatch/upload";

/**
 * confirmLines are the sheet lines for a dispatch: settings, the prompt, then any additional
 * instructions as their own labeled block.
 * imageCount is the number of attached images (not yet uploaded when the
 * sheet is shown, so it is not in body).
 */
export function confirmLines(body, imageCount = 0) {
  const rows = [`agent: ${body.agent}`, `project: ${body.project_dir}`];
  if (imageCount) rows.push(`images: ${imageCount}`);
  if (body.harness) rows.push(`harness: ${body.harness}`);
  if (body.backend) rows.push(`backend: ${body.backend}`);
  if (body.model) rows.push(`model: ${body.model}`);
  if (body.effort) rows.push(`effort: ${body.effort}`);
  if (body.skip_review) rows.push("code review: skipped");
  if (body.template) rows.push(`template: ${body.template}`);
  const lines = [rows.join("\n"), body.prompt];
  if (body.instructions) lines.push(`additional instructions (system prompt):\n${body.instructions}`);
  return lines;
}

/** actionsFor decides which action-bar sections a window shows. */
export function actionsFor(win, pane) {
  if (pane && pane.verdict === "awaiting_input" && pane.dialog) return "answer";
  const s = effectiveState(win);
  if (s === "working") return "interrupt";
  if (s === "idle" || s === "done" || s === "attention") return "reply"; // a waiting window is idle at the prompt
  // Blocked in the record but idle at the prompt with no dialog (a stale
  // block, e.g. after a cron timeout C-c): the human can still reply.
  if (s === "blocked" && pane && pane.verdict === "idle" && !pane.dialog) return "reply";
  return "none";
}

/**
 * actionsWithQueue is actionsFor for a server that can queue a message to a
 * working agent: "queue" (composer plus a small Interrupt) replaces
 * "interrupt" when hasQueue is set.
 */
export function actionsWithQueue(win, pane, hasQueue) {
  const kind = actionsFor(win, pane);
  return kind === "interrupt" && hasQueue ? "queue" : kind;
}

/** buildCommandRequest builds POST …/command (a Claude Code slash command). */
export function buildCommandRequest(session, windowId, text) {
  return { method: "POST", path: `${windowApiPath(session, windowId)}/command`, body: { text } };
}

/** COMMAND_MAX is the longest slash command the server accepts (characters). */
export const COMMAND_MAX = 2000;

/** SLASH_COMMANDS are common Claude Code built-ins offered while typing "/". */
export const SLASH_COMMANDS = [
  { name: "/compact", hint: "Summarise the conversation" },
  { name: "/clear", hint: "Start a fresh conversation" },
  { name: "/context", hint: "Show context usage" },
  { name: "/cost", hint: "Show token cost" },
  { name: "/model", hint: "Switch model (opens a menu)" },
  { name: "/status", hint: "Show status" },
  { name: "/review", hint: "Review a pull request" },
  { name: "/memory", hint: "Edit memory (opens a menu)" },
  { name: "/resume", hint: "Resume a conversation (opens a menu)" },
];

/** isClaudeWindow: the window row's harness is Claude Code ("" = claude). */
export function isClaudeWindow(win) {
  const h = (win?.harness ?? "").trim().toLowerCase();
  return h === "" || h === "claude";
}

/**
 * commandWord is the first word of text after trimming leading space when it
 * is a slash command, else null. A first word with a second "/" (a path such
 * as /Users/me/file.go) is not a command.
 */
export function commandWord(text) {
  const t = (text ?? "").trimStart();
  if (!t.startsWith("/")) return null;
  const word = t.split(/\s/, 1)[0];
  return word.indexOf("/", 1) >= 0 ? null : word;
}

/** isSlashCommand: text should be sent with the command action. */
export function isSlashCommand(text) {
  return commandWord(text) !== null;
}

const COMMAND_NAME_RE = /^[A-Za-z0-9][A-Za-z0-9:_-]*$/;

/** commandError mirrors the server's checks; "" when text is a valid command. */
export function commandError(text) {
  const t = (text ?? "").trim();
  if (!t.startsWith("/")) return "A command must start with /";
  if (/[\r\n]/.test(t)) return "A command must be a single line";
  if ([...t].length > COMMAND_MAX) return `A command is at most ${COMMAND_MAX} characters`;
  const name = t.slice(1).split(" ", 1)[0];
  if (!COMMAND_NAME_RE.test(name)) return "Invalid command name";
  return "";
}

/**
 * commandSuggestions filters SLASH_COMMANDS by the typed first word (prefix,
 * case-insensitive). Only while that word is still being typed (no space yet
 * and a single "/"); empty otherwise.
 */
export function commandSuggestions(text) {
  const t = (text ?? "").trimStart();
  if (!t.startsWith("/") || /\s/.test(t) || t.indexOf("/", 1) >= 0) return [];
  const p = t.toLowerCase();
  return SLASH_COMMANDS.filter((c) => c.name.startsWith(p) && c.name !== p);
}

/** commandConfirm is the confirm sheet for a destructive command, else null. */
export function commandConfirm(text) {
  return commandWord(text) === "/clear"
    ? { title: "Clear this conversation?", lines: ["Runs /clear: the agent forgets the conversation so far."], confirmLabel: "Clear", danger: true }
    : null;
}

export function buildQueueRequest(session, windowId, text, images) {
  return { method: "POST", path: `${windowApiPath(session, windowId)}/queue`, body: messageBody(text, images) };
}

/** UNCONFIRMED_TOAST is shown when a message was typed into the pane but the
 * server could not confirm it submitted ({"unconfirmed":true}): it may sit in
 * the input box (say behind a dialog). The draft is still cleared, since a
 * resend would type it twice. */
export const UNCONFIRMED_TOAST = "Typed into the pane but not confirmed sent; check the pane";

/** sentToast is the toast text for a successful write's response body. */
export function sentToast(res) {
  return res?.unconfirmed === true ? UNCONFIRMED_TOAST : "Sent";
}

/**
 * dialogQuestion is the line of a dialog that asks the question: the last
 * line ending in "?" before the first option, else the line just before the
 * options, else the first line.
 */
export function dialogQuestion(dialog) {
  const lines = (dialog?.text ?? "").split("\n").map((l) => l.trim()).filter(Boolean);
  const first = lines.findIndex((l) => /^\d+\.\s/.test(l));
  const head = first < 0 ? lines : lines.slice(0, first);
  for (let i = head.length - 1; i >= 0; i--) if (head[i].endsWith("?")) return head[i];
  return head[head.length - 1] ?? lines[0] ?? "";
}

/**
 * focusedOption is the key of the dialog option the pane's cursor (❯) is
 * on, which is the option Claude Code recommends by default; "" when the
 * pane shows none of the dialog's options focused.
 */
export function focusedOption(paneText, dialog) {
  const keys = new Set((dialog?.options ?? []).map((o) => o.key));
  const plain = (paneText ?? "").replace(ESC_RE, "");
  let found = "";
  for (const m of plain.matchAll(/❯\s*(\d{1,2})\.\s/g)) if (keys.has(m[1])) found = m[1];
  return found;
}

/**
 * shortModel trims a model id for a chip: "claude-" prefix and a trailing
 * date stamp go ("claude-sonnet-4-20250514" -> "sonnet-4").
 */
export function shortModel(model) {
  if (!model) return "";
  return model.replace(/^claude-/, "").replace(/-\d{8}$/, "").replace(/\[.*\]$/, "");
}

/** formatCost renders a USD cost: "$0.98", "$12.30", "<$0.01". */
export function formatCost(usd) {
  if (!(usd > 0)) return "";
  if (usd < 0.01) return "<$0.01";
  return `$${usd.toFixed(2)}`;
}

/** taskLine is the task the window was given: its ticket title, else its issue, else "". */
export function taskLine(win) {
  const title = win?.detail?.title?.trim();
  if (title) return title;
  if (win?.issue > 0) return `Issue #${win.issue}`;
  if (win?.ticket) return /^\d+$/.test(win.ticket) ? `Issue #${win.ticket}` : win.ticket;
  return "";
}

/**
 * recordedTask is the task line of a window with no ticket: the one-line task
 * recorded at dispatch (detail.task), else the first line of its prompt.
 */
function recordedTask(win) {
  const t = win?.detail?.task?.trim();
  if (t) return t;
  const first = (win?.detail?.prompt ?? "").split("\n").map((l) => l.trim()).find(Boolean) ?? "";
  return first.length > 120 ? `${first.slice(0, 119)}…` : first;
}

/**
 * headerLines are the window header's two text lines. task is the task the
 * window was given; recap is what it is doing (away summary or session title),
 * shown in place of the last tool call. A task recap repeats the task line, so
 * it stands in for the task only when there is none. With neither, the task
 * line falls back to the last tool call, keeping the header to one line.
 */
export function headerLines(win) {
  let task = taskLine(win) || recordedTask(win);
  let recap = "";
  if (win && hasRecap(win)) {
    if (win.recap_source !== "task") recap = win.recap;
    else if (!task) task = win.recap.replace(/^#\d+\s+/, "");
  }
  if (!task && !recap) task = win?.activity ?? "";
  return { task, recap };
}

/**
 * fullPrompt is the text the task line expands to: the window's full initial
 * prompt (detail.prompt), or "" when there is none or it adds nothing over the
 * collapsed line (same words ignoring whitespace), so the line stays inert.
 */
export function fullPrompt(win, line) {
  const p = (win?.detail?.prompt ?? "").trim();
  if (!p) return "";
  const norm = (s) => s.replace(/\s+/g, " ").trim();
  return norm(p) === norm(line ?? "") ? "" : p;
}

/** stateLabel is the header pill text: "working for 3m", "idle". */
export function stateLabel(win, nowMs, index) {
  const s = displayState(win, index);
  let text = s;
  if (s === "waiting") text = waitingLabel((index ? index.get(windowNode(win)) : win.waiting_on).length);
  else if (s === "attention") text = attentionLabel(win.attention);
  const since = formatSince(win.blocked_since || win.state_since, nowMs);
  return since ? `${text} for ${since}` : text;
}

/**
 * headerChips lists the window's chips, present fields only, as
 * {text, href?, kind}: PR (link), context, cost, model, then window id and
 * mode.
 */
export function headerChips(win, safeUrl) {
  const chips = [];
  const pr = safeUrl(win.pr_url ?? "");
  if (pr) chips.push({ kind: "pr", text: win.pr_number ? `PR #${win.pr_number}` : prLabel(pr), href: pr });
  if (win.context_pct) chips.push({ kind: "ctx", text: `${Math.round(win.context_pct)}% ctx` });
  const cost = formatCost(win.detail?.cost_usd);
  if (cost) chips.push({ kind: "cost", text: cost });
  const model = shortModel(win.detail?.model);
  if (model) chips.push({ kind: "model", text: model });
  const id = [win.handle, win.mode].filter(Boolean).join(" · ");
  if (id) chips.push({ kind: "id", text: id });
  return chips;
}

/** prLabel is "PR #8" for a GitHub pull URL, else "PR". */
function prLabel(url) {
  const m = /\/pull\/(\d+)(?:[/?#]|$)/.exec(url);
  return m ? `PR #${m[1]}` : "PR";
}

/** FRESH_MS is how long after a pane change the liveness chip reads as fresh. */
export const FRESH_MS = 10000;

/**
 * liveness describes the pane bar's liveness chip. offlineSince (ms) is set
 * while the window cannot be fetched (or the live feed is down); otherwise
 * the chip says how long ago the pane last changed. Returns {text, kind}
 * with kind "offline", "fresh" or "stale"; text "" before the first fetch.
 */
export function liveness({ lastChangeAt, offlineSince }, nowMs) {
  if (offlineSince) return { text: `offline since ${formatClock(offlineSince)}`, kind: "offline" };
  if (!lastChangeAt) return { text: "", kind: "stale" };
  const s = Math.max(0, Math.floor((nowMs - lastChangeAt) / 1000));
  const ago = s < 60 ? `${s}s` : formatSince(new Date(lastChangeAt).toISOString(), nowMs);
  return { text: `updated ${ago} ago`, kind: nowMs - lastChangeAt < FRESH_MS ? "fresh" : "stale" };
}

/** backoffDelay is the reconnect delay in ms for the nth failed attempt (0-based), capped at 30s. */
export function backoffDelay(attempt) {
  return Math.min(30000, 1000 * 2 ** attempt);
}

/** applyWindow upserts a window into a fleet body, creating the group if needed. */
export function applyWindow(fleet, win) {
  const groups = (fleet.groups ?? []).map((g) => ({ ...g, windows: [...(g.windows ?? [])] }));
  let group = groups.find((g) => g.session === win.session);
  if (!group) {
    group = { session: win.session, project: win.project, dir: "", windows: [] };
    groups.push(group);
  }
  const i = group.windows.findIndex((w) => w.window_id === win.window_id);
  if (i >= 0) group.windows[i] = win;
  else group.windows.push(win);
  return { ...fleet, groups };
}

/** applyGone removes a window, and its group if that leaves it with no windows and no shells. */
export function applyGone(fleet, session, windowId) {
  const groups = (fleet.groups ?? [])
    .map((g) =>
      g.session === session ? { ...g, windows: (g.windows ?? []).filter((w) => w.window_id !== windowId) } : g,
    )
    .filter((g) => g.windows.length > 0 || (g.shells ?? []).length > 0);
  return { ...fleet, groups };
}

/** urlBase64ToBytes decodes a VAPID public key. */
export function urlBase64ToBytes(s) {
  const pad = "=".repeat((4 - (s.length % 4)) % 4);
  const raw = atob((s + pad).replace(/-/g, "+").replace(/_/g, "/"));
  return Uint8Array.from(raw, (c) => c.charCodeAt(0));
}

/** safeHttpsUrl returns the normalised URL when s parses as an https URL, else "". */
export function safeHttpsUrl(s) {
  try {
    const u = new URL(s);
    return u.protocol === "https:" ? u.href : "";
  } catch {
    return "";
  }
}

/**
 * parseControl parses a terminal control frame: {type:"size", cols, rows,
 * read_only} or {type:"ping"}. Anything else returns null.
 */
export function parseControl(text) {
  let m;
  try {
    m = JSON.parse(text);
  } catch {
    return null;
  }
  if (!m || typeof m !== "object") return null;
  if (m.type === "ping") return { type: "ping" };
  if (m.type === "size" && Number.isInteger(m.cols) && Number.isInteger(m.rows) && m.cols > 0 && m.rows > 0) {
    return { type: "size", cols: Math.min(m.cols, 1000), rows: Math.min(m.rows, 1000), readOnly: m.read_only === true };
  }
  return null;
}

/**
 * fitFontSize scales a font so cols columns fill width. measured is the
 * rendered width of those columns at font size base; xterm cell width is
 * linear in font size. The result is clamped to [min, max].
 */
export function fitFontSize(width, measured, base, min = 5, max = 16) {
  if (!(width > 0) || !(measured > 0) || !(base > 0)) return base;
  const f = Math.floor(((base * width) / measured) * 10) / 10;
  return Math.max(min, Math.min(max, f));
}

/**
 * KEY_BAR lists the extra keys a phone keyboard lacks. Arrow keys depend on
 * the terminal's cursor-key mode (see keySequence).
 */
export const KEY_BAR = [
  { label: "Esc", seq: "\x1b" },
  { label: "Tab", seq: "\t" },
  { label: "^C", seq: "\x03" },
  { label: "←", arrow: "D" },
  { label: "↑", arrow: "A" },
  { label: "↓", arrow: "B" },
  { label: "→", arrow: "C" },
  { label: "1", seq: "1" },
  { label: "2", seq: "2" },
  { label: "⏎", seq: "\r" },
];

/** keySequence returns the bytes a key-bar key sends. */
export function keySequence(key, applicationCursor) {
  if (key.arrow) return `\x1b${applicationCursor ? "O" : "["}${key.arrow}`;
  return key.seq;
}

// ---------------------------------------------------------------------------
// Pane rendering (Reflow mode): ANSI SGR parsing and line normalisation.

const ESC_RE = /\x1b(?:\[([0-9;:?<=> ]*)([@-~])|\]([^\x07\x1b]*)(?:\x07|\x1b\\)|[@-Z\\-_])/g;

const BASE16 = [
  "#000000", "#cd3131", "#0dbc79", "#e5e510", "#2472c8", "#bc3fbc", "#11a8cd", "#e5e5e5",
  "#666666", "#f14c4c", "#23d18b", "#f5f543", "#3b8eea", "#d670d6", "#29b8db", "#ffffff",
];

/** ansiColor maps a 0-255 palette index to a CSS hex colour. */
export function ansiColor(n) {
  if (n < 16) return BASE16[n];
  if (n >= 232) {
    const v = 8 + (n - 232) * 10;
    return `#${[v, v, v].map((x) => x.toString(16).padStart(2, "0")).join("")}`;
  }
  const i = n - 16;
  const lv = (c) => (c === 0 ? 0 : 55 + c * 40);
  const rgb = [Math.floor(i / 36), Math.floor(i / 6) % 6, i % 6].map(lv);
  return `#${rgb.map((x) => x.toString(16).padStart(2, "0")).join("")}`;
}

const hex2 = (n) => Math.max(0, Math.min(255, n | 0)).toString(16).padStart(2, "0");

/** applySgr folds one SGR parameter list into style (a fresh object is returned). */
function applySgr(style, paramStr) {
  const p = paramStr === "" ? [0] : paramStr.replace(/:/g, ";").split(";").map((x) => (x === "" ? 0 : Number(x)));
  let s = { ...style };
  for (let i = 0; i < p.length; i++) {
    const c = p[i];
    if (c === 0) s = {};
    else if (c === 1) s.bold = true;
    else if (c === 2) s.dim = true;
    else if (c === 3) s.italic = true;
    else if (c === 4) s.underline = true;
    else if (c === 7) s.inverse = true;
    else if (c === 22) { delete s.bold; delete s.dim; }
    else if (c === 23) delete s.italic;
    else if (c === 24) delete s.underline;
    else if (c === 27) delete s.inverse;
    else if (c >= 30 && c <= 37) s.fg = ansiColor(c - 30);
    else if (c >= 90 && c <= 97) s.fg = ansiColor(c - 90 + 8);
    else if (c >= 40 && c <= 47) s.bg = ansiColor(c - 40);
    else if (c >= 100 && c <= 107) s.bg = ansiColor(c - 100 + 8);
    else if (c === 39) delete s.fg;
    else if (c === 49) delete s.bg;
    else if (c === 38 || c === 48) {
      const key = c === 38 ? "fg" : "bg";
      if (p[i + 1] === 5 && Number.isFinite(p[i + 2])) {
        s[key] = ansiColor(Math.max(0, Math.min(255, p[i + 2])));
        i += 2;
      } else if (p[i + 1] === 2) {
        // Tolerate the colon form with an empty colour-space id (38:2::r:g:b).
        let j = i + 2;
        if (p.length - j >= 4) j++;
        s[key] = `#${hex2(p[j])}${hex2(p[j + 1])}${hex2(p[j + 2])}`;
        i = j + 2;
      }
    }
  }
  return s;
}

/**
 * parseAnsi splits text into lines of styled runs. SGR and OSC 8 hyperlinks
 * are interpreted; every other escape sequence is dropped. A run is {t, fg?,
 * bg?, bold?, dim?, italic?, underline?, inverse?, href?} with colours as CSS
 * hex strings and href an http(s) URL from an OSC 8 link. Style and link
 * carry across lines, as they do in a terminal.
 */
export function parseAnsi(text) {
  const lines = [[]];
  let style = {};
  let href = "";
  const push = (t) => {
    if (t) lines[lines.length - 1].push(href ? { t, ...style, href } : { t, ...style });
  };
  const feed = (chunk) => {
    const parts = chunk.replace(/\r/g, "").split("\n");
    parts.forEach((part, i) => {
      if (i > 0) lines.push([]);
      push(part);
    });
  };
  let last = 0;
  for (const m of text.matchAll(ESC_RE)) {
    feed(text.slice(last, m.index));
    last = m.index + m[0].length;
    if (m[2] === "m") style = applySgr(style, m[1]);
    else if (m[3] !== undefined && m[3].startsWith("8;")) {
      // OSC 8 ; params ; URI. The URI may itself contain ";".
      const rest = m[3].slice(2);
      const semi = rest.indexOf(";");
      href = semi < 0 ? "" : safeHttpUrl(rest.slice(semi + 1));
    }
  }
  feed(text.slice(last));
  return lines;
}

/** safeHttpUrl returns the normalised URL when s parses as an http(s) URL, else "". */
export function safeHttpUrl(s) {
  try {
    const u = new URL(s);
    return (u.protocol === "https:" || u.protocol === "http:") && u.hostname ? u.href : "";
  } catch {
    return "";
  }
}

const URL_RE = /https?:\/\/[^\s<>"`\u2800]+/gi;
const URL_TRAIL = ".,;:!?'\"";
const CLOSERS = { ")": "(", "]": "[", "}": "{" };

/** trimUrl drops trailing punctuation and closers that do not balance an opener in the URL. */
function trimUrl(u) {
  for (;;) {
    const last = u[u.length - 1];
    if (last === undefined) return u;
    if (URL_TRAIL.includes(last)) u = u.slice(0, -1);
    else if (CLOSERS[last]) {
      const count = (ch) => u.split(ch).length - 1;
      if (count(last) > count(CLOSERS[last])) u = u.slice(0, -1);
      else return u;
    } else return u;
  }
}

/**
 * findUrlRanges returns the http(s) URLs in text as {start, end, url}, with
 * trailing punctuation removed (balanced brackets stay) and markdown
 * [text](url) split at "](". Other schemes are never matched.
 */
export function findUrlRanges(text) {
  const out = [];
  for (const m of text.matchAll(URL_RE)) {
    let cand = m[0];
    const md = cand.indexOf("](");
    // "[https://a](https://b)": the first URL ends at "]"; the second is
    // found by the next pass over the remainder.
    const parts = [];
    let off = 0;
    while (md >= 0 && cand.includes("](", off)) {
      const i = cand.indexOf("](", off);
      parts.push([off, i]);
      off = i + 2;
    }
    const pieces = parts.length ? parts : [];
    pieces.push([off, cand.length]);
    for (let [a, b] of pieces) {
      let seg = cand.slice(a, b);
      if (a > 0) {
        const mm = /^https?:\/\/\S+/i.exec(seg);
        if (!mm) continue;
        seg = mm[0];
      }
      seg = trimUrl(seg);
      if (!safeHttpUrl(seg)) continue;
      out.push({ start: m.index + a, end: m.index + a + seg.length, url: seg });
    }
  }
  return out;
}

/**
 * splitRunsByRanges splits runs at the [start, end) boundaries of ranges
 * ({start, end, url}, indices into the runs' joined text) and sets href on
 * the pieces inside a range. Styles are kept, so a link that crosses a style
 * change becomes several runs sharing one href.
 */
export function splitRunsByRanges(runs, ranges) {
  if (ranges.length === 0) return runs;
  const out = [];
  let pos = 0;
  for (const r of runs) {
    const runEnd = pos + r.t.length;
    let cur = pos;
    for (const g of ranges) {
      if (g.end <= cur || g.start >= runEnd) continue;
      const a = Math.max(g.start, cur);
      const b = Math.min(g.end, runEnd);
      if (a > cur) out.push({ ...r, t: r.t.slice(cur - pos, a - pos) });
      out.push({ ...r, t: r.t.slice(a - pos, b - pos), href: g.url });
      cur = b;
    }
    if (cur < runEnd) out.push({ ...r, t: r.t.slice(cur - pos) });
    pos = runEnd;
  }
  return out;
}

const URL_CONT_RE = /^[A-Za-z0-9\-._~:/?#@!$&'()*+,;=%[\]]+$/;
// A continuation must carry a query/fragment character: file paths and
// hyphenated words ("internal/x/y.js", "well-known") are never glued on.
const URL_CONT_HINT = /[?&=%#]/;

/**
 * linkifyBlocks turns plain-text http(s) URLs in blocks ({runs} items; {rule}
 * items pass through) into runs with href. Runs that already carry an OSC 8
 * href win and are never re-detected. A URL that ends exactly at the end of a
 * line continues onto the next line when that line, after its indent, is a
 * single URL-safe token containing a query or fragment character (?&=%#); both
 * fragments then link to the joined URL.
 */
export function linkifyBlocks(blocks) {
  const text = blocks.map((b) => (b.runs ? b.runs.map((r) => r.t).join("") : null));
  const ranges = blocks.map(() => []);
  const taken = (b, a, e) => {
    let pos = 0;
    for (const r of b.runs) {
      const end = pos + r.t.length;
      if (r.href && a < end && e > pos) return true;
      pos = end;
    }
    return false;
  };
  for (let i = 0; i < blocks.length; i++) {
    if (text[i] === null) continue;
    const found = findUrlRanges(text[i]).filter((g) => !taken(blocks[i], g.start, g.end));
    ranges[i].push(...found);
    const lastR = found[found.length - 1];
    if (!lastR || lastR.end !== text[i].length) continue;
    // Wrapped URL: absorb continuation lines.
    let url = lastR.url;
    let j = i + 1;
    const frags = [];
    while (j < blocks.length && text[j] !== null) {
      const t = text[j];
      const lead = t.length - t.trimStart().length;
      const tok = t.trim();
      if (!tok || !URL_CONT_RE.test(tok) || !URL_CONT_HINT.test(tok) || taken(blocks[j], 0, t.length)) break;
      const trimmed = trimUrl(tok);
      if (!safeHttpUrl(url + trimmed)) break;
      url += trimmed;
      frags.push({ j, start: lead, end: lead + trimmed.length });
      if (trimmed.length !== tok.length) break;
      j++;
    }
    if (frags.length === 0) continue;
    ranges[i][ranges[i].length - 1] = { ...lastR, url };
    for (const f of frags) ranges[f.j].push({ start: f.start, end: f.end, url });
    i = frags[frags.length - 1].j;
  }
  return blocks.map((b, i) => (b.runs && ranges[i].length ? { ...b, runs: splitRunsByRanges(b.runs, ranges[i]) } : b));
}

const RULE_CH = "─━═┄┈╌╍┅┉╴╶╸╺";
const CORNER_CH = "╭╮╰╯┌┐└┘┏┓┗┛╔╗╚╝├┤┬┴┼┠┨┯┷╠╣╦╩╬";
const RULE_ONLY = new RegExp(`^[${RULE_CH}${CORNER_CH}\\s]*[${RULE_CH}]{3}[${RULE_CH}${CORNER_CH}\\s]*$`);
const RULE_LABEL = new RegExp(`^[${CORNER_CH}]?[${RULE_CH}]{2,}\\s+(.*?[^${RULE_CH}${CORNER_CH}\\s].*?)\\s+[${RULE_CH}]{2,}[${CORNER_CH}]?$`);
const BLANKISH = /^[\s⠀]*$/;
const SIDE_CH = "│┃║";

/** ruleOf returns {label} when plain is a horizontal rule, else null. */
export function ruleOf(plain) {
  const s = plain.replace(/[⠀]/g, " ").trim();
  if (RULE_ONLY.test(s)) return { label: "" };
  const m = RULE_LABEL.exec(s);
  return m ? { label: m[1].trim() } : null;
}

const isSpace = (ch) => ch === " " || ch === "\t" || ch === "⠀";

/** normalizeCells cleans one line (an array of {ch, s} cells) for narrow reading. */
function normalizeCells(cells) {
  let c = cells.slice();
  const trimEnd = () => {
    while (c.length && isSpace(c[c.length - 1].ch)) c.pop();
  };
  const trimStart = () => {
    while (c.length && isSpace(c[0].ch)) c.shift();
  };
  trimEnd();
  // Right-aligned padding: braille blanks, or a deep run of plain spaces
  // before a short segment.
  let lead = 0;
  while (lead < c.length && isSpace(c[lead].ch)) lead++;
  const padded = c.slice(0, lead).some((x) => x.ch === "⠀") || (lead >= 16 && c.length - lead <= 60);
  if (padded) trimStart();
  // Box side borders (dialog and prompt boxes).
  let i = 0;
  while (i < c.length && c[i].ch === " ") i++;
  if (i < c.length && SIDE_CH.includes(c[i].ch)) {
    c.splice(0, i + 1);
    if (c.length && c[0].ch === " ") c.shift();
  }
  trimEnd();
  if (c.length && SIDE_CH.includes(c[c.length - 1].ch)) c.pop();
  trimEnd();
  // Interior alignment padding containing braille becomes a plain gap.
  const out = [];
  for (let k = 0; k < c.length; k++) {
    if (isSpace(c[k].ch)) {
      let e = k;
      let braille = false;
      while (e < c.length && isSpace(c[e].ch)) {
        if (c[e].ch === "⠀") braille = true;
        e++;
      }
      if (braille) out.push({ ch: " ", s: c[k].s }, { ch: " ", s: c[k].s });
      else out.push(...c.slice(k, e));
      k = e - 1;
    } else out.push(c[k]);
  }
  return out;
}

function cellsToRuns(cells) {
  const runs = [];
  for (const { ch, s } of cells) {
    const prev = runs[runs.length - 1];
    if (prev && prev.s === s) prev.t += ch;
    else runs.push({ s, t: ch });
  }
  return runs.map(({ s, t }) => ({ t, ...s }));
}

/**
 * normalizePane turns captured pane text (ANSI allowed) into render blocks:
 * {rule: label} for a horizontal rule, or {runs} for a text line (an empty
 * runs array is a blank line). See the numbered rules in the pane view:
 * trailing whitespace trimmed, braille/right-alignment padding collapsed,
 * rule-only lines become one rule, box side borders stripped, 3+ blank lines
 * collapse to one.
 */
export function normalizePane(text) {
  return collapseBlanks(lineBlocks(parseAnsi(text)));
}

/** lineBlocks maps parsed lines to one block each, before blank collapsing. */
function lineBlocks(lines) {
  return lines.map((runs) => {
    const plain = runs.map((r) => r.t).join("");
    const rule = ruleOf(plain);
    if (rule) return { rule: rule.label };
    const cells = runs.flatMap((r) => {
      const { t, ...s } = r;
      return Array.from(t, (ch) => ({ ch, s }));
    });
    const norm = normalizeCells(cells);
    if (norm.length === 0 || BLANKISH.test(norm.map((x) => x.ch).join(""))) return { runs: [] };
    return { runs: cellsToRuns(norm) };
  });
}

/** collapseBlanks collapses 3+ consecutive blank lines to one. */
function collapseBlanks(blocks) {
  const out = [];
  for (let i = 0; i < blocks.length; i++) {
    if (blocks[i].runs && blocks[i].runs.length === 0) {
      let j = i;
      while (j < blocks.length && blocks[j].runs && blocks[j].runs.length === 0) j++;
      const n = j - i;
      for (let k = 0; k < (n >= 3 ? 1 : n); k++) out.push({ runs: [] });
      i = j - 1;
    } else out.push(blocks[i]);
  }
  return out;
}

const blockText = (b) => (b.runs ? b.runs.map((r) => r.t).join("") : "");
const isPromptLine = (b) => /^[>❯]/.test(blockText(b));
const isBlank = (b) => b.runs !== undefined && b.runs.length === 0;

/**
 * promptOf describes the prompt box's input lines: text is what was typed
 * (the leading ">" or "❯" dropped, trimmed), and empty is true when nothing
 * was. Dim-only text after the glyph is Claude Code's placeholder hint and
 * counts as empty.
 */
function promptOf(blocks) {
  const typed = blocks.map((b, i) => {
    const runs = b.runs ?? [];
    const kept = runs.filter((r) => !r.dim);
    let t = kept.map((r) => r.t).join("");
    if (i === 0) t = t.replace(/^\s*[>❯]/, "");
    return t.trim();
  });
  const text = typed.filter(Boolean).join("\n");
  return { text, empty: text === "" };
}

/**
 * findPromptBox locates Claude Code's prompt input box in render blocks: a
 * rule, a line starting with ">" or "❯", optional continuation lines, then
 * the last rule. Returns {start, end} (the two rule indices) or null.
 */
function findPromptBox(blocks) {
  let end = -1;
  for (let i = blocks.length - 1; i >= 0; i--) {
    if (blocks[i].rule !== undefined) {
      end = i;
      break;
    }
  }
  let start = -1;
  for (let i = end - 1; i >= 0 && end >= 0; i--) {
    if (blocks[i].rule !== undefined) {
      start = i;
      break;
    }
  }
  if (start < 0 || end - start < 2 || !isPromptLine(blocks[start + 1])) return null;
  return { start, end };
}

/**
 * splitPane is normalizePane plus detection of Claude Code's trailing chrome:
 * the prompt input box and everything after the rule that closes it.
 * Returns {body, status, prompt}:
 *   - prompt is null when no prompt box is found, else {text, empty}.
 *   - status is null when there is no prompt box or nothing below it,
 *     otherwise {lines} with the raw plain lines (padding intact, trailing
 *     blank lines dropped).
 *   - body ends at the box's closing rule when something is typed in it;
 *     when the prompt is empty the box is left out (body ends at the last
 *     non-blank line above it), since an empty box says nothing.
 */
export function splitPane(text) {
  const lines = parseAnsi(text);
  const blocks = lineBlocks(lines);
  const box = findPromptBox(blocks);
  if (!box) return { body: collapseBlanks(blocks), status: null, prompt: null };
  const prompt = promptOf(blocks.slice(box.start + 1, box.end));
  const raw = lines.slice(box.end + 1).map((runs) => runs.map((r) => r.t).join("").replace(/\s+$/, ""));
  while (raw.length && raw[raw.length - 1].replace(/[\s⠀]/g, "") === "") raw.pop();
  let body = blocks.slice(0, prompt.empty ? box.start : box.end + 1);
  if (prompt.empty) {
    let n = body.length;
    while (n > 0 && isBlank(body[n - 1])) n--;
    body = body.slice(0, n);
  }
  return { body: collapseBlanks(body), status: raw.length ? { lines: raw } : null, prompt };
}

/**
 * paneLinesForExact returns the lines of pane text the Exact view writes to
 * its terminal: Claude Code's footer below the prompt box (statusline, mode
 * line) is dropped, as are trailing blank lines, so the terminal can be sized
 * to its content with no blank band. ANSI escapes are kept. Without a prompt
 * box only trailing blank lines are dropped.
 */
export function paneLinesForExact(text) {
  const raw = text.replace(/\r/g, "").split("\n");
  const blocks = lineBlocks(parseAnsi(text));
  const box = findPromptBox(blocks);
  // parseAnsi splits on the same newlines, so block i is raw line i.
  const lines = box ? raw.slice(0, box.end + 1) : raw;
  const plain = (l) => l.replace(ESC_RE, "").replace(/[\s⠀]/g, "");
  let n = lines.length;
  while (n > 0 && plain(lines[n - 1]) === "") n--;
  return lines.slice(0, n);
}

/**
 * exactRows is how many terminal rows the Exact view shows: as many as fit
 * availHeight at cellHeight, but never more than the content (contentLines)
 * or the pane itself (paneRows), and at least one.
 */
export function exactRows(contentLines, paneRows, availHeight, cellHeight) {
  const cap = Math.max(1, Math.min(contentLines || 1, paneRows || contentLines || 1));
  if (!(availHeight > 0) || !(cellHeight > 0)) return cap;
  return Math.max(1, Math.min(cap, Math.floor(availHeight / cellHeight)));
}

/** TOOL_GLYPHS start Claude Code's tool and result lines (●, ⏺, ⎿, └, …). */
const TOOL_GLYPHS = "●⏺⎿└✻✶✳✢◼☐☒✔✓✗·*";
const HANG_RE = new RegExp(`^([ \\t]*)([${TOOL_GLYPHS}][ \\t]+)?`);

/**
 * hangingIndent is the indent, in columns, for wrapped continuations of a
 * reflowed line: its leading whitespace, plus a leading tool glyph and the
 * space after it, so a wrapped "⎿ ok …" continues under "ok". At least 2
 * (a wrapped line is always set off) and at most 16.
 */
export function hangingIndent(plain) {
  const m = HANG_RE.exec(plain);
  const n = m ? m[0].length : 0;
  return Math.max(2, Math.min(16, n));
}

/** paneModeOrDefault validates a persisted pane mode. */
export function paneModeOrDefault(v) {
  return v === "exact" ? "exact" : "reflow";
}

/** INTERRUPT_FOLLOWUP_MS: an interrupt counts as the cause of the reply box appearing within this window. */
export const INTERRUPT_FOLLOWUP_MS = 10000;

// --- Remote approvals ("away mode") -----------------------------------------

/** approvalHash is the app route for one approval (or the list when id is empty). */
export function approvalHash(id) {
  return id ? `#/approvals/${encodeURIComponent(id)}` : "#/approvals";
}

/** approvalApiPath is the GET path of one approval (a paired host's id is "host:id"). */
export function approvalApiPath(id) {
  return `/v1/approvals/${encodeURIComponent(id)}`;
}

/**
 * approvalAnswerPath is where an approval's answer is posted: this machine's
 * route, or for a paired host's approval (approval.host set, id
 * "host:id") the laptop's proxy to that host.
 */
export function approvalAnswerPath(approval) {
  const host = approval?.host ?? "";
  const id = String(approval?.id ?? "");
  if (host && id.startsWith(`${host}:`)) {
    return `/v1/hosts/${encodeURIComponent(host)}/approvals/${encodeURIComponent(id.slice(host.length + 1))}`;
  }
  return approvalApiPath(id);
}

/**
 * isHostApprovalId reports whether an approval id is a paired host's
 * ("homelab:<id>"). The laptop keeps no history of those: once one leaves
 * the pending list there is nothing to look up.
 */
export function isHostApprovalId(id) {
  const s = String(id ?? "");
  const i = s.indexOf(":");
  return i > 0 && HOST_NAME_RE.test(s.slice(0, i)) && i < s.length - 1;
}

/** hostAnsweredText says what this phone did with a paired host's approval that is no longer pending. */
export function hostAnsweredText(decision) {
  return decision === "allow" ? "You approved this. It is no longer waiting." : "You denied this. It is no longer waiting.";
}

/** approvalSession is the session of the window an approval is for, host-qualified for a paired host's. */
export function approvalSession(a) {
  return hostSession(a?.host ?? "", a?.session ?? "");
}

/**
 * buildApprovalRequest builds the answer for an approval as it was shown: the
 * body carries the payload hash of exactly that version, so the server
 * refuses (409) anything that changed or was already answered.
 */
export function buildApprovalRequest(approval, decision) {
  if (decision !== "allow" && decision !== "deny") throw new Error(`invalid decision ${decision}`);
  if (!approval || !approval.id || !approval.payload_sha256) throw new Error("no approval to answer");
  return {
    method: "POST",
    path: approvalAnswerPath(approval),
    body: { decision, payload_sha256: approval.payload_sha256 },
  };
}

/**
 * withReceived stamps an approval with the local time it arrived, so the
 * countdown runs on the phone's clock (the laptop's may differ).
 */
export function withReceived(approval, nowMs) {
  return { ...approval, received_ms: nowMs };
}

/** upsertApproval adds or replaces an approval, keeping the list oldest first. */
export function upsertApproval(list, approval) {
  const rest = (list ?? []).filter((a) => a.id !== approval.id);
  rest.push(approval);
  return rest.sort((a, b) => (a.opened < b.opened ? -1 : a.opened > b.opened ? 1 : a.id < b.id ? -1 : 1));
}

/** removeApproval drops an approval by id. */
export function removeApproval(list, id) {
  return (list ?? []).filter((a) => a.id !== id);
}

/** approvalsForWindow lists the pending approvals a window is asking for. */
export function approvalsForWindow(list, session, windowId) {
  return (list ?? []).filter((a) => approvalSession(a) === session && a.window_id === windowId);
}

/** secondsLeft is the approval's remaining time on the phone's clock. */
export function secondsLeft(approval, nowMs) {
  const base = Number(approval.seconds_remaining) || 0;
  const elapsed = approval.received_ms ? Math.floor((nowMs - approval.received_ms) / 1000) : 0;
  return Math.max(0, base - elapsed);
}

/** formatCountdown renders seconds as m:ss. */
export function formatCountdown(secs) {
  const s = Math.max(0, Math.floor(secs));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

/**
 * approvalProject is the project a dispatch approval targets: the pending
 * view's details.project, or a history entry's target_project ("" if unknown).
 */
export function approvalProject(a) {
  return a?.details?.project || a?.target_project || "";
}

/** approvalSummary is the one-line description of what is being asked. */
export function approvalSummary(a) {
  const s = approvalAsk(a);
  // A paired host's approval, answered through the laptop: say whose.
  // No-break space: "on" and the host never wrap apart.
  return a.host ? `${s} on\u00a0${a.host}` : s;
}

/** approvalAsk is approvalSummary without the host. */
function approvalAsk(a) {
  const who = a.asking_agent || "An agent";
  if (a.kind === "dispatch") {
    if (a.details?.unparsed) return `${who} wants to run a command containing agentctl dispatch`;
    const agent = a.details?.agent || a.target_agent || "an agent";
    const project = approvalProject(a);
    const host = a.details?.host;
    return `${who} wants to dispatch ${agent}${project ? ` to ${project}` : ""}${host ? ` on ${host}` : ""}`;
  }
  if (a.kind === "cron") return `${who} wants to schedule ${a.target_agent || "an agent"}`;
  if (a.kind === "template") {
    const act = (a.details?.mode || "change template").replace(/ template$/, "");
    return `${who} wants to ${act} template${a.details?.template ? ` ${a.details.template}` : ""}`;
  }
  return `${who} wants to run a command`;
}

/**
 * UNPARSED_DISPATCH_WARNING is shown instead of a dispatch's fields when the
 * hook could not read them from a real invocation (details.unparsed). Same
 * text as tui.UnparsedDispatchWarning.
 */
export const UNPARSED_DISPATCH_WARNING = "dispatch text inside a script; fields not shown";

/**
 * approvalRows is a dispatch approval's resolved where/how block as compact
 * rows: {label, value, detail, flag}, plus badge on a remote Host row.
 * detail is muted context (the full dir,
 * where a value came from); flag marks something to look at twice (a
 * different project). Rows whose value is unknown are left out; no details
 * (older hook, bash and cron kinds) gives [].
 */
export function approvalRows(a) {
  const d = a?.kind === "dispatch" || a?.kind === "template" ? a.details : null;
  if (!d) return [];
  const rows = [];
  const add = (label, value, detail = "", flag = "", text = "") => {
    if (!value) return;
    const row = { label, value, detail, flag };
    if (text) row.text = text;
    rows.push(row);
  };
  // Dispatch text inside a script (heredoc, -c string): nothing was read
  // from a real argv, so only a warning; the raw command is shown below.
  if (a.kind === "dispatch" && d.unparsed) {
    add("Warning", "not parsed", "", UNPARSED_DISPATCH_WARNING);
    return rows;
  }
  // A dispatch to a paired remote host: the host first, badged, since
  // every row below is that machine's plan; why the plan is missing, flagged.
  if (a.kind === "dispatch" && d.host) {
    rows.push({ label: "Host", value: d.host, detail: "", flag: d.unavailable || "", badge: "remote" });
  }
  add("Template", d.template);
  // A template change has no launch to describe: its name, action and agent.
  if (a.kind === "template") {
    add("Action", d.mode);
    add("Agent", d.agent);
    return rows;
  }
  // The issue a `dispatch --issue N` works on (details.issue_info): the
  // number with a "closed" flag right after it, the title, up to four
  // labels (then +N); or why it could not be read, flagged.
  const iss = d.issue_info;
  if (iss) {
    const num = a.issue ? `#${a.issue}` : "issue";
    if (iss.unavailable) add("Issue", num, iss.unavailable, "details unavailable");
    else {
      const closed = String(iss.state || "").toLowerCase() === "closed";
      add("Issue", num, labelList(iss.labels), closed ? "closed" : "", iss.title || "");
    }
    if (iss.spec_key) add("Spec", iss.spec_key, `${formatBytes(iss.spec_bytes || 0)} injected`);
  }
  if (d.project) add("Project", d.project, d.dir, d.other_project ? `not ${d.asking_project || "the asking project"}` : "");
  // A cwd the command changes before dispatching: the project is not known.
  else if (d.dir_source) add("Project", "unknown", "", d.dir_source);
  add("Agent", d.agent, d.agent_source);
  add("Model", d.model, d.model_source);
  add("Backend", d.backend);
  add("Harness", d.harness);
  add("Account", d.account);
  const how = [d.worktree, d.permission_mode ? `${d.permission_mode} permissions` : ""].filter(Boolean).join(" · ");
  // An issue dispatch already names its issue above: only how it runs.
  if (iss) add("Runs", how);
  else add("Mode", d.mode, how);
  return rows;
}

/** approvalRowText renders one approvalRows row as plain text. */
export function approvalRowText(r) {
  const extra = [r.badge, r.detail, r.flag ? `⚠ ${r.flag}` : ""].filter(Boolean).join(" · ");
  return `${r.label.toLowerCase()}: ${r.value}${r.text ? ` ${r.text}` : ""}${extra ? ` (${extra})` : ""}`;
}

/** APPROVAL_MAX_LABELS is how many issue labels an approval row lists before "+N". */
export const APPROVAL_MAX_LABELS = 4;

/** labelList joins up to APPROVAL_MAX_LABELS labels and counts the rest as "+N". */
export function labelList(labels) {
  const ls = (labels || []).filter(Boolean);
  const shown = ls.slice(0, APPROVAL_MAX_LABELS).join(", ");
  const rest = ls.length - APPROVAL_MAX_LABELS;
  return rest > 0 ? `${shown} +${rest}` : shown;
}

/**
 * approvalPromptLabel labels an approval's prompt block. An issue dispatch's
 * prompt is the issue and its ticket spec as the worker gets them: the Spec
 * row already names the spec, so the label only adds what the rows do not
 * say (spec only, an issue without a spec, a cut text).
 */
export function approvalPromptLabel(a) {
  if (a.kind === "cron") return "Job";
  if (a.kind === "template") return "Template";
  const iss = a.kind === "dispatch" ? a.details?.issue_info : null;
  if (!iss) return "Prompt";
  const parts = [];
  if (iss.unavailable && iss.spec_key) parts.push("spec only");
  else if (!iss.spec_key) parts.push("issue");
  if (iss.truncated) parts.push("shown truncated");
  return parts.length ? `Prompt (${parts.join(", ")})` : "Prompt";
}

/** PROMPT_FOLD_LINES is how many lines a long prompt shows before "Show all". */
export const PROMPT_FOLD_LINES = 12;

/**
 * promptFold says whether a prompt is long enough to fold behind a "Show all"
 * toggle, and how many lines it has.
 */
export function promptFold(text) {
  const s = String(text ?? "");
  const lines = s === "" ? 0 : s.split("\n").length;
  const fold = lines > PROMPT_FOLD_LINES || s.length > PROMPT_FOLD_LINES * 80;
  const label = lines > PROMPT_FOLD_LINES ? `Show all ${lines} lines` : "Show all";
  return { lines, fold, label };
}

/** approvalBannerText is the fleet banner for n pending approvals ("" for none). */
export function approvalBannerText(n) {
  if (!n) return "";
  return n === 1 ? "1 approval waiting" : `${n} approvals waiting`;
}

/** approvalConfirmTitle is the allow sheet's title for an approval kind. */
function approvalConfirmTitle(kind) {
  if (kind === "dispatch") return "Approve this dispatch?";
  if (kind === "cron") return "Approve this schedule?";
  if (kind === "template") return "Approve this template change?";
  return "Approve this command?";
}

/**
 * approvalNeedsConfirm says whether answering needs the confirm sheet. A
 * dispatch approval's card already shows everything, so allowing it sends
 * straight away; Deny, an unparsed dispatch (only the raw command to go on)
 * and every other kind keep the sheet.
 */
export function approvalNeedsConfirm(a, decision) {
  // An unparsed dispatch card shows only the raw command, like a bash one.
  return !(a.kind === "dispatch" && decision === "allow" && !a.details?.unparsed);
}

/** approvalConfirm is the confirm sheet for answering an approval: everything that runs, in full. */
export function approvalConfirm(a, decision) {
  const allow = decision === "allow";
  const head = [approvalSummary(a), `from: ${a.asking_agent || "an agent"}${a.project ? ` (${a.project})` : ""}`];
  const rows = approvalRows(a);
  if (rows.length) {
    head.push(...rows.map(approvalRowText));
  } else if (a.kind === "dispatch") {
    head.push(`target agent: ${a.target_agent || "(default)"}`);
    if (a.issue) head.push(`issue: #${a.issue}`);
  } else if (a.kind === "cron") {
    head.push(`scheduled agent: ${a.target_agent || "(unknown)"}`);
  }
  const lines = [head.join("\n")];
  if (a.prompt) lines.push(a.prompt);
  lines.push(a.command);
  return {
    title: allow ? approvalConfirmTitle(a.kind) : "Deny?",
    lines,
    confirmLabel: allow ? "Approve" : "Deny",
    danger: !allow,
  };
}

/**
 * resolvedText describes a resolved approval ({outcome, source, resolved_at,
 * opened}) in one line, e.g. "Approved from device-00bb · 2m ago".
 */
export function resolvedText(r, nowMs) {
  const ago = formatSince(r.resolved_at, nowMs);
  const when = ago ? ` · ${ago} ago` : "";
  const opened = Date.parse(r.opened);
  const done = Date.parse(r.resolved_at);
  let head;
  switch (r.outcome) {
    case "approved":
    case "denied": {
      const verb = r.outcome === "approved" ? "Approved" : "Denied";
      if (r.source === "laptop") head = `Already answered on the laptop: ${r.outcome}`;
      else head = r.source ? `${verb} from ${r.source}` : verb;
      break;
    }
    case "answered":
      head = r.source === "laptop" ? "Already answered on the laptop" : "Already answered";
      break;
    case "timed_out": {
      const secs = Number.isFinite(opened) && Number.isFinite(done) ? Math.max(0, Math.round((done - opened) / 1000)) : 0;
      head = secs >= 60 ? `Timed out after ${Math.floor(secs / 60)}m` : secs > 0 ? `Timed out after ${secs}s` : "Timed out";
      break;
    }
    default:
      head = "No longer waiting";
  }
  return head + when;
}

/** HUB_SESSION is the tmux hub session; its windows are never closable (server rule). */
const HUB_SESSION = "agentctl-hub";

/** SWIPE_SLOP is the movement in px after which a gesture's direction is locked. */
export const SWIPE_SLOP = 10;

/** SWIPE_REVEAL is the width in px of the red Close action a committed swipe uncovers. */
export const SWIPE_REVEAL = 88;

/**
 * canSwipeClose reports whether a row offers swipe-to-close: the write feature
 * is on, the window is idle or done and not waiting on sub-agents (closing it
 * would close them), and it is not a hub session. index is an optional
 * waitingIndex; without one, win.waiting_on (set by sortGroups) is used. The
 * server still re-verifies the pane and may answer 409.
 */
export function canSwipeClose(win, session, features, index) {
  if (!win || !hasFeature(features, "write")) return false;
  if (session === HUB_SESSION) return false;
  const s = displayState(win, index);
  return s === "idle" || s === "done";
}

/** swipeAxis locks a gesture to "x" or "y" once it moves past the slop; "" until then. */
export function swipeAxis(dx, dy, slop = SWIPE_SLOP) {
  const ax = Math.abs(dx);
  const ay = Math.abs(dy);
  if (Math.max(ax, ay) < slop) return "";
  return ax > ay ? "x" : "y";
}

/** swipeOffset maps a drag to a row offset: leftward only, never past the row width. */
export function swipeOffset(dx, width) {
  return Math.max(-width, Math.min(0, dx));
}

/**
 * swipeCommit decides a release: commit when dragged past 38% of the row width
 * or flung left faster than 0.6 px/ms over at least 40px. dx is negative leftward.
 */
export function swipeCommit(dx, width, velocity = 0) {
  if (width <= 0 || dx >= 0) return false;
  const dist = -dx;
  if (dist >= width * 0.38) return true;
  return velocity < -0.6 && dist >= 40;
}

/**
 * defaultAgentFor picks the agent the Dispatch screen should preselect for the
 * project at projectDir: that project's default_agent when it is one of the
 * listed agent names. Returns "" (keep the current selection) when the user
 * already picked an agent by hand, the project is unknown, or its default is
 * empty or not listed.
 */
export function defaultAgentFor(projects, projectDir, agentNames, userPicked) {
  if (userPicked) return "";
  const p = (projects ?? []).find((x) => x.dir === projectDir);
  const def = p?.default_agent ?? "";
  return def && (agentNames ?? []).includes(def) ? def : "";
}

/**
 * agentGroups orders the /v1/agents list for the project at projectDir: that
 * project's own agents first (labelled with its name, sorted by name), then
 * the global ones ("global"). Agents of other projects are left out, since
 * they do not resolve in this project. With none of the project's own agents
 * it returns one unlabelled group of the globals. Empty groups are dropped.
 */
export function agentGroups(agents, projectDir) {
  const list = agents ?? [];
  const own = list.filter((a) => a.scope === "project" && projectDir && a.project_dir === projectDir);
  const globals = list.filter((a) => a.scope !== "project");
  if (own.length === 0) return globals.length ? [{ label: "", agents: globals }] : [];
  const byName = (a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0);
  const groups = [
    { label: own[0].project || "project", agents: [...own].sort(byName) },
    { label: "global", agents: globals },
  ];
  return groups.filter((g) => g.agents.length > 0);
}

/** formatBytes renders a byte count as "1.5 GB". */
export function formatBytes(n) {
  if (!Number.isFinite(n) || n < 0) return "";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${i === 0 ? v : v.toFixed(v >= 10 ? 0 : 1)} ${units[i]}`;
}

/** formatUptime renders seconds as "3d 4h", "2h 05m" or "5m". */
export function formatUptime(sec) {
  if (!Number.isFinite(sec) || sec < 0) return "";
  const m = Math.floor(sec / 60);
  const h = Math.floor(m / 60);
  const d = Math.floor(h / 24);
  if (d > 0) return `${d}d ${h % 24}h`;
  if (h > 0) return `${h}h ${String(m % 60).padStart(2, "0")}m`;
  if (m > 0) return `${m}m`;
  return `${Math.floor(sec)}s`;
}

/**
 * hostLevels grades the values of a GET /v1/host body: "bad" for load above
 * the core count, swap over 75% used, memory pressure warn/critical (critical
 * and a near-full swap are "bad", warn is "warn"), CPU over 90%.
 */
export function hostLevels(body) {
  const host = body?.host ?? {};
  const out = { load: "", cpu: "", memory: "", swap: "", pressure: "" };
  if (host.load && host.cores) {
    if (host.load.l1 > host.cores) out.load = "bad";
    else if (host.load.l1 > host.cores * 0.7) out.load = "warn";
  }
  if (typeof host.cpu_percent === "number") out.cpu = host.cpu_percent > 90 ? "bad" : host.cpu_percent > 70 ? "warn" : "";
  if (host.memory?.total) {
    const used = 1 - host.memory.available / host.memory.total;
    out.memory = used > 0.9 ? "bad" : used > 0.8 ? "warn" : "";
  }
  if (host.swap?.total) {
    const used = host.swap.used / host.swap.total;
    out.swap = used > 0.75 ? "bad" : used > 0.5 ? "warn" : "";
  }
  if (host.memory_pressure === "critical") out.pressure = "bad";
  else if (host.memory_pressure === "warn") out.pressure = "warn";
  return out;
}

/**
 * hostConnection summarises client-side connection numbers from a probe: the
 * round-trip of the request (ms), and the clock skew as the server time minus
 * the midpoint of the request, in ms (positive: the server is ahead).
 */
export function hostConnection(serverTime, sentMs, receivedMs) {
  const rtt = Math.max(0, Math.round(receivedMs - sentMs));
  const t = Date.parse(serverTime);
  const skew = Number.isNaN(t) ? null : Math.round(t - (sentMs + receivedMs) / 2);
  return { rtt, skew };
}

/** pushSample appends a sample, keeping the last n. */
export function pushSample(samples, v, n = 8) {
  return [...samples, v].slice(-n);
}

/** formatSkew renders clock skew in ms as "+0.3s" / "in sync". */
export function formatSkew(ms) {
  if (ms === null || ms === undefined) return "unknown";
  if (Math.abs(ms) < 500) return "in sync";
  return `${ms > 0 ? "+" : "-"}${(Math.abs(ms) / 1000).toFixed(1)}s`;
}

// ---- Schedules (cron jobs) ----

/** RESERVED_JOB_NAMES are job names the Schedules routes cannot address. */
export const RESERVED_JOB_NAMES = ["new"];

/**
 * parseSchedulesRoute reads what follows "#/schedules": nothing (list), "new",
 * "<name>" (card), "<name>/edit" or "<name>/copy".
 */
export function parseSchedulesRoute(rest) {
  const base = { name: "schedules" };
  if (rest.length === 0) return { ...base, view: "list" };
  if (rest[0] === "new") return { ...base, view: "new" };
  let job = "";
  try {
    job = decodeURIComponent(rest[0]);
  } catch {
    return { ...base, view: "list" };
  }
  const view = { edit: "edit", copy: "copy" }[rest[1]] ?? "job";
  return { ...base, view, job };
}

/** scheduleHash is the route of a job's card, edit form or copy form. */
export function scheduleHash(job, view = "") {
  if (!job) return "#/schedules";
  return `#/schedules/${encodeURIComponent(job)}${view ? `/${view}` : ""}`;
}

const SCHED_DAYS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];

/**
 * formatNextFire is a fire time for a list row: relative under 24h
 * ("in 3h 20m"), else "Mon 07:31"; "" for no time.
 */
export function formatNextFire(iso, now = Date.now()) {
  if (!iso) return "";
  const t = new Date(iso);
  if (Number.isNaN(t.getTime())) return "";
  const mins = Math.round((t.getTime() - now) / 60000);
  if (mins < 1) return "now";
  if (mins < 60) return `in ${mins}m`;
  if (mins < 24 * 60) {
    const m = mins % 60;
    return `in ${Math.floor(mins / 60)}h${m ? ` ${m}m` : ""}`;
  }
  return `${SCHED_DAYS[t.getDay()]} ${formatClock(t.getTime())}`;
}

/** formatAgo is a past time as "5m ago", "3h ago" or "2d ago". */
export function formatAgo(iso, now = Date.now()) {
  const t = new Date(iso).getTime();
  if (!iso || Number.isNaN(t)) return "";
  const mins = Math.max(0, Math.round((now - t) / 60000));
  if (mins < 1) return "just now";
  if (mins < 60) return `${mins}m ago`;
  if (mins < 48 * 60) return `${Math.floor(mins / 60)}h ago`;
  return `${Math.floor(mins / 1440)}d ago`;
}

/** runResultLabel describes a run entry: "fired", "skipped: usage 5h 82%", "failed: ...". */
export function runResultLabel(e) {
  if (!e) return "";
  const r = e.result ?? "";
  const note = e.note ?? "";
  if (r.startsWith("skipped:")) return `skipped: ${note || r.slice("skipped:".length)}`;
  if (r.startsWith("failed:")) return `failed: ${note || r.slice("failed:".length)}`;
  return note && r !== "fired" ? `${r}: ${note}` : r;
}

/** scheduleGlyph is {glyph, kind} for a job row; kind drives the colour. */
export function scheduleGlyph(st) {
  if (!st.enabled) return { glyph: "\u23F8", kind: "paused" };
  if (st.failed_last) return { glyph: "!", kind: "failed" };
  if (st.running) return { glyph: "\u25CF", kind: "running" };
  return { glyph: "\u23F2", kind: "enabled" };
}

/** scheduleWhen is the right-hand "next fire" text of a list row. */
export function scheduleWhen(st, now = Date.now()) {
  // A one-shot that ran or was missed: its words say when.
  if (st.job?.state === "completed") return "done";
  if (st.job?.state === "expired") return "expired";
  if (!st.enabled) return "paused";
  if (st.invalid || st.schedule_error) return "invalid";
  return formatNextFire(st.next_fire, now) || "never";
}

/** scheduleScheduleText is the schedule in words, or the raw expression. */
export function scheduleScheduleText(st) {
  return st.words || st.job?.schedule || "";
}

/** scheduleLastText is "last: failed: reason · 2h ago" for a row, "" for no runs. */
export function scheduleLastText(st, now = Date.now()) {
  if (!st.last) return "";
  const ago = formatAgo(st.last.ts, now);
  return `last: ${runResultLabel(st.last)}${ago ? ` \u00B7 ${ago}` : ""}`;
}

/** scheduleException is the chip for a run that was skipped, "" otherwise. */
export function scheduleException(st) {
  return st.last?.result?.startsWith("skipped:") ? runResultLabel(st.last) : "";
}

/** scheduleBanners are the warnings above the list. */
export function scheduleBanners(ov) {
  const out = [];
  if (ov && ov.scheduler_installed === false) out.push("Scheduler not installed: run `agentctl cron install` on the Mac, or no job will fire.");
  if (ov && ov.enabled === false) out.push("Scheduled runs are switched off (cron.enabled is false). Nothing will fire.");
  return out;
}

/** dirName is the last path segment of a dir. */
export function dirName(dir) {
  return (dir ?? "").replace(/\/+$/, "").split("/").pop() || dir || "";
}

const DEFAULT_SIMPLE = { kind: "weekdays", minute: 0, hour: 9, days: [] };

/**
 * newScheduleForm is the form model. base is the full stored job (every field
 * the form does not show rides along on save: PUT replaces the whole job).
 * simple is the server's picker model for the stored schedule, or null: then
 * the form opens in Custom with the raw expression.
 */
export function newScheduleForm({ job = null, simple = null, promptText = "", copy = false, words = "", templateText = "" } = {}) {
  const base = job ? structuredClone(job) : {};
  const custom = job ? !simple : false;
  const sim = simple ?? DEFAULT_SIMPLE;
  return {
    original: job && !copy ? job.name : "",
    oldWhen: words || job?.schedule || "",
    base,
    name: copy ? `${job.name}-copy` : (job?.name ?? ""),
    dir: job?.dir ?? "",
    agent: job?.agent ?? "",
    prompt: job ? (job.prompt || promptText || "") : "",
    promptKey: job?.prompt_key && !job.prompt ? job.prompt_key : "",
    promptKeyText: job?.prompt_key && !job.prompt ? promptText : "",
    // The prompt source: "prompt" (inline or a context key) or "template"
    // (a prompt template read from the project at every fire).
    source: job?.template ? "template" : "prompt",
    template: job?.template ?? "",
    templateText,
    mode: custom ? "custom" : sim.kind,
    minute: sim.minute,
    hour: sim.hour,
    days: [...(sim.days ?? DEFAULT_SIMPLE.days)],
    raw: job?.schedule ?? "",
    worktree: job ? job.worktree !== false : true,
    model: job?.model ?? "",
    effort: job?.effort ?? "",
    backend: job?.backend ?? "",
    account: job?.account ?? "",
    timeout: job?.timeout ?? "",
    overlap: job?.overlap || "skip",
    catchup: job?.catchup || "latest",
    gate5h: job?.skip_if_usage_above?.five_hour ? String(job.skip_if_usage_above.five_hour) : "",
    gate7d: job?.skip_if_usage_above?.seven_day ? String(job.skip_if_usage_above.seven_day) : "",
    // A copy is saved paused; an edit leaves enabled alone.
    enabled: copy ? false : undefined,
  };
}

/**
 * scheduleBody builds the create/update/preview body: every field the form
 * loaded or edited, so PUT never resets one (worktree is always explicit).
 */
export function scheduleBody(f) {
  const job = { ...f.base };
  job.name = f.original || f.name.trim();
  job.dir = f.dir;
  job.agent = f.agent;
  const promptChanged = f.promptKey && f.prompt !== f.promptKeyText;
  if (f.source === "template") {
    // The template is the prompt; an empty agent means the template's.
    job.template = f.template;
    delete job.prompt;
    delete job.prompt_key;
    delete job.prompt_source_key;
  } else if (f.promptKey && !promptChanged) {
    job.prompt_key = f.promptKey;
    delete job.prompt;
  } else {
    // Typed text is no longer the copy of the key it was pinned from.
    if (f.prompt !== f.base.prompt) delete job.prompt_source_key;
    job.prompt = f.prompt;
    delete job.prompt_key;
  }
  if (f.source !== "template") delete job.template;
  job.worktree = f.worktree;
  for (const k of ["model", "effort", "backend", "account", "timeout"]) {
    if (f[k]) job[k] = f[k];
    else delete job[k];
  }
  job.overlap = f.overlap;
  job.catchup = f.catchup;
  const gate = {};
  if (Number(f.gate5h) > 0) gate.five_hour = Number(f.gate5h);
  if (Number(f.gate7d) > 0) gate.seven_day = Number(f.gate7d);
  if (Object.keys(gate).length) job.skip_if_usage_above = gate;
  else delete job.skip_if_usage_above;
  // An edit never sends enabled: omitted keeps the stored flag.
  if (f.enabled !== undefined) job.enabled = f.enabled;
  else delete job.enabled;
  const body = { job };
  if (f.mode === "custom") job.schedule = f.raw.trim();
  else {
    body.simple = { kind: f.mode, minute: Number(f.minute) || 0, hour: Number(f.hour) || 0 };
    if (f.mode === "days") body.simple.days = [...f.days].sort((a, b) => a - b);
    delete job.schedule;
  }
  return body;
}

/** previewBody is the preview request: the save body plus the stored name. */
export function previewBody(f) {
  const b = scheduleBody(f);
  if (f.original) b.original = f.original;
  return b;
}

/** fieldErrors maps a response's field errors to {field: message}. */
export function fieldErrors(errors) {
  const out = {};
  for (const e of errors ?? []) out[e.field] ??= e.message;
  return out;
}

/** formClientErrors are the checks the server cannot do before a round trip. */
export function formClientErrors(f) {
  const out = {};
  if (!f.original && RESERVED_JOB_NAMES.includes(f.name.trim())) out.name = `"${f.name.trim()}" is reserved; pick another name`;
  if (f.mode === "days" && f.days.length === 0) out.schedule = "Pick at least one day";
  if (f.mode === "custom" && !f.raw.trim()) out.schedule = "Enter a cron expression";
  if (f.source === "template" && !f.template) out.template = "Pick a template";
  return out;
}

/** advancedSummary lists the non-default advanced settings, "" when all defaults. */
export function advancedSummary(f) {
  const out = [];
  if (!f.worktree) out.push("no worktree");
  if (f.model) out.push(`model ${f.model}`);
  if (f.effort) out.push(`effort ${f.effort}`);
  if (f.backend) out.push(`backend ${f.backend}`);
  if (f.account) out.push(`account ${f.account}`);
  if (f.timeout) out.push(`timeout ${f.timeout}`);
  if (f.overlap !== "skip") out.push(`overlap ${f.overlap}`);
  if (f.catchup !== "latest") out.push(`catchup ${f.catchup}`);
  if (f.gate5h || f.gate7d) out.push(`usage gate ${f.gate5h || "default"}/${f.gate7d || "default"}`);
  return out.join(" \u00B7 ");
}

/** tildePath shortens a path under home-like prefixes for display. */
export function tildePath(dir) {
  return (dir ?? "").replace(/^\/(?:Users|home)\/[^/]+/, "~");
}

// The worktree phrases of the cron approval popup (cron_preview.go).
const WORKTREE_ON = "a worktree per fire";
const WORKTREE_OFF = "runs in the project checkout";

/** worktreeFact is the card's Worktree line. */
export function worktreeFact(job) {
  return job.worktree === false ? `off (${WORKTREE_OFF})` : `on (${WORKTREE_ON})`;
}

const USAGE_STEPS = [50, 60, 70, 80, 90];

/** TIMEOUT_PRESETS are the timeout select's values; "" = none. */
export const TIMEOUT_PRESETS = ["", "15m", "30m", "45m", "1h", "2h"];

/**
 * usageOptions are the options of one "Skip above" select: [value, label].
 * "" is the global threshold (named), 100 is "off". A stored value that is
 * not a step is kept as its own option.
 */
export function usageOptions(global, current = "") {
  const out = [["", `global (${global || "?"}%)`], ...USAGE_STEPS.map((n) => [String(n), String(n)]), ["100", "off"]];
  if (current && !out.some(([v]) => v === String(current))) out.splice(out.length - 1, 0, [String(current), `${current}`]);
  return out;
}

/** timeoutIsPreset reports whether a stored timeout is one of the presets. */
export function timeoutIsPreset(v) {
  return TIMEOUT_PRESETS.includes(v ?? "");
}

const FIELD_LABELS = {
  dir: "project", agent: "agent", prompt: "prompt", template: "prompt", schedule: "when", worktree: "worktree", model: "model", effort: "effort",
  backend: "backend", account: "account", timeout: "timeout", overlap: "overlap", catchup: "catch-up", usage: "skip above",
};
const FIELD_DEFAULTS = { model: "agent default", effort: "default", backend: "default", account: "default", timeout: "none", overlap: "skip", catchup: "latest" };

function gateText(g) {
  if (!g || (!g.five_hour && !g.seven_day)) return "global";
  const f = (v) => (!v ? "global" : v >= 100 ? "off" : `${v}%`);
  return `5h ${f(g.five_hour)}, 7d ${f(g.seven_day)}`;
}

/**
 * changeLines lists the fields that differ between the stored job and the one
 * the preview would save as "label  old \u2192 new" rows. oldWhen/newWhen are the
 * schedule in words.
 */
export function changeLines(oldJob, newJob, oldWhen = "", newWhen = "") {
  const o = oldJob ?? {};
  const n = newJob ?? {};
  const out = [];
  const row = (k, a, b) => out.push(`${FIELD_LABELS[k]}  ${a || FIELD_DEFAULTS[k] || "none"} \u2192 ${b || FIELD_DEFAULTS[k] || "none"}`);
  const clip = (t) => (t.length > 40 ? `${t.slice(0, 40).trim()}\u2026` : t);
  if (o.dir !== n.dir) row("dir", tildePath(o.dir), tildePath(n.dir));
  if ((o.agent ?? "") !== (n.agent ?? "")) row("agent", o.agent || (o.template ? "template's" : ""), n.agent || (n.template ? "template's" : ""));
  const op = schedulePromptLabel(o);
  const np = schedulePromptLabel(n);
  if (op !== np) row("prompt", clip(op.replace(/\s+/g, " ")), clip(np.replace(/\s+/g, " ")));
  if (o.schedule !== n.schedule) row("schedule", oldWhen || o.schedule, newWhen || n.schedule);
  if ((o.worktree !== false) !== (n.worktree !== false)) row("worktree", o.worktree === false ? "off" : "on", n.worktree === false ? "off" : "on");
  for (const k of ["model", "effort", "backend", "account", "timeout"]) if ((o[k] ?? "") !== (n[k] ?? "")) row(k, o[k], n[k]);
  if ((o.overlap || "skip") !== (n.overlap || "skip")) row("overlap", o.overlap || "skip", n.overlap || "skip");
  if ((o.catchup || "latest") !== (n.catchup || "latest")) row("catchup", o.catchup || "latest", n.catchup || "latest");
  if (gateText(o.skip_if_usage_above) !== gateText(n.skip_if_usage_above)) row("usage", gateText(o.skip_if_usage_above), gateText(n.skip_if_usage_above));
  return out;
}

/**
 * schedulePromptSource says where a job's prompt came from, or "" for an
 * inline prompt or a template: a prompt pinned from a context key, or a
 * legacy unpinned key (read at every run) with the command that pins it.
 */
export function schedulePromptSource(job) {
  if (!job || job.template) return "";
  if (job.prompt_key && !job.prompt) {
    return `context key ${job.prompt_key}, UNPINNED: read at every run, so it can change without approval. ` +
      `Pin it with: agentctl cron edit ${job.name} --prompt-key ${job.prompt_key}`;
  }
  if (job.prompt_source_key) return `copied from context key ${job.prompt_source_key} (pinned)`;
  return "";
}

/**
 * schedulePromptLabel names what a job runs in one line: "template triage",
 * "context key spec (unpinned)", or the inline prompt.
 */
export function schedulePromptLabel(job) {
  if (job?.template) return `template ${job.template}`;
  return job?.prompt || (job?.prompt_key ? `context key ${job.prompt_key} (unpinned)` : "");
}

/** scheduleAgentText is the agent a job runs, naming a template's default. */
export function scheduleAgentText(job, templateAgent = "") {
  if (job?.agent) return job.agent;
  if (job?.mode === "improve") return "fleet-improver";
  if (job?.template) return templateAgent ? `${templateAgent} (from template ${job.template})` : `the agent of template ${job.template}`;
  return "";
}

/** projectAgent joins a project and an agent as "project \u203A agent"; a missing half shows alone. */
export function projectAgent(project, agent) {
  return [project, agent].filter(Boolean).join(" \u203A ");
}

/** scheduleRowActivity is a list row's "project \u203A agent" line; a template job names its template ("project \u203A agent \u00B7 template X"). */
export function scheduleRowActivity(job, project) {
  if (job?.mode === "improve") return projectAgent(project, `${scheduleAgentText(job)} \u00B7 fleet improve`);
  if (!job?.template) return projectAgent(project, job?.agent);
  const tpl = `template ${job.template}`;
  return projectAgent(project, job.agent ? `${job.agent} \u00B7 ${tpl}` : tpl);
}

/**
 * scheduleReview are the lines of the review sheet, which must say what runs,
 * where, when, unattended, and the next fires. p is the preview response; for
 * an edit the changed fields are listed old \u2192 new.
 */
export function scheduleReview(p, f) {
  const job = p.job;
  const where = `${tildePath(job.dir)} (${job.worktree === false ? WORKTREE_OFF : WORKTREE_ON})`;
  const when = p.words || p.schedule;
  const tz = p.time_zone ? ` ${p.time_zone}` : "";
  const lines = [];
  lines.push(
    [
      `Runs   ${scheduleAgentText(job, f?.templateAgent ?? "")} in ${where}`,
      `When   ${when}${tz}`,
      `Mode   unattended${p.permission_mode ? `, permission mode ${p.permission_mode}` : ""}, until paused`,
    ].join("\n"),
  );
  if (p.next_fires_text?.length) lines.push(`Next: ${p.next_fires_text.join(", ")}`);
  if (f?.original) {
    const ch = changeLines(f.base, job, f.oldWhen, when);
    if (ch.length) lines.push(`Changes:\n${ch.join("\n")}`);
  }
  const adv = f ? advancedSummary(f) : "";
  if (adv) lines.push(`Advanced: ${adv}`);
  if (job.mode === "improve") {
    lines.push(`Fleet improve: ${p.improve_summary || "reviews the fleet's recent sessions and applies fixes"}${job.prompt ? `\nTheme: ${job.prompt}` : ""}`);
  } else if (job.template) {
    lines.push(`Prompt: template ${job.template} (read from the project at every run)${f?.templateText ? `\n${f.templateText}` : ""}`);
  } else {
    const from = schedulePromptSource(job);
    lines.push(`Prompt${from ? ` (${from})` : ""}:\n${job.prompt || ""}`);
  }
  return lines;
}

/** runResultCard describes a run entry on the card: "failed \u00B7 launch: reason", "skipped \u00B7 usage 5h 82%". */
export function runResultCard(e) {
  if (!e) return "";
  const r = e.result ?? "";
  const note = e.note ?? "";
  if (r.startsWith("failed:")) return `failed \u00B7 ${r.slice(7)}${note ? `: ${note}` : ""}`;
  if (r.startsWith("skipped:")) return `skipped \u00B7 ${note || r.slice(8)}`;
  return note && r !== "fired" ? `${r}: ${note}` : r;
}

/** cardStatus is the card's lead line: {glyph, kind, text}. next is the next fire text. */
export function cardStatus(st, next = "") {
  const g = scheduleGlyph(st);
  let state = st.enabled ? (st.running ? "running" : "enabled") : "paused";
  if (st.invalid || st.schedule_error) state = "invalid";
  const parts = [state];
  if (st.enabled && !st.invalid && !st.schedule_error) parts.push(next ? `next ${next}` : "no next fire");
  return { glyph: g.glyph, kind: st.invalid || st.schedule_error ? "failed" : g.kind, text: parts.join(" \u00B7 ") };
}

/** cardLastFailure is "Last run failed \u00B7 launch: reason \u00B7 2h ago", "" unless the newest run failed. */
export function cardLastFailure(st, now = Date.now()) {
  if (!st.last?.result?.startsWith("failed:")) return "";
  const ago = formatAgo(st.last.ts, now);
  return `Last run ${runResultCard(st.last)}${ago ? ` \u00B7 ${ago}` : ""}`;
}


// ---- artifacts ----

/** ARTIFACT_TOKEN_MAX_AGE_MS is how old a raw_url token may get before the viewer refetches it (tokens last ~24h). */
export const ARTIFACT_TOKEN_MAX_AGE_MS = 60 * 60 * 1000;

/**
 * parseArtifactsRoute reads #/artifacts[?window=<id>&session=<s>] (the list,
 * optionally filtered to one window) and #/artifacts/<id>[/<rev>] (the viewer).
 */
export function parseArtifactsRoute(parts, query = "") {
  const dec = (v) => {
    try {
      return decodeURIComponent(v);
    } catch {
      return "";
    }
  };
  if (parts.length === 0) {
    const q = new URLSearchParams(query);
    const windowId = q.get("window") ?? "";
    const session = q.get("session") ?? "";
    return windowId && session ? { name: "artifacts", view: "list", filter: { session, windowId } } : { name: "artifacts", view: "list", filter: null };
  }
  if (parts[0] === "manage" && parts.length === 1) return { name: "artifacts", view: "manage", state: parseManageQuery(query) };
  const id = dec(parts[0]);
  if (!id) return { name: "artifacts", view: "list", filter: null };
  const rev = parts[1] && /^\d+$/.test(parts[1]) ? Number(parts[1]) : null;
  return { name: "artifacts", view: "viewer", id, rev };
}

/** artifactHash is the viewer route; rev null means the latest. */
export function artifactHash(id, rev = null) {
  return `#/artifacts/${encodeURIComponent(id)}${rev ? `/${rev}` : ""}`;
}

/** artifactsHash is the list route, optionally filtered to one window. */
export function artifactsHash(filter = null) {
  if (!filter) return "#/artifacts";
  return `#/artifacts?window=${encodeURIComponent(filter.windowId)}&session=${encodeURIComponent(filter.session)}`;
}

/** artifactsForWindow keeps the artifacts published from one window. */
export function artifactsForWindow(list, session, windowId) {
  return (list ?? []).filter((a) => a.window_id === windowId && a.session === session);
}

/** artifactChipText is the window detail chip: "◆ 2 artifacts". */
export function artifactChipText(n) {
  return `◆ ${n} artifact${n === 1 ? "" : "s"}`;
}

/** artifactTokenStale reports whether a detail fetched at fetchedAt is old enough that its token URLs should be refreshed. */
export function artifactTokenStale(fetchedAt, now = Date.now(), maxAge = ARTIFACT_TOKEN_MAX_AGE_MS) {
  if (!Number.isFinite(fetchedAt)) return true;
  return now - fetchedAt >= maxAge;
}

const ARTIFACT_ICONS = { html: "◧", markdown: "¶", image: "▣", text: "≡" };

/** artifactIcon is the row glyph of a kind. */
export function artifactIcon(kind) {
  return ARTIFACT_ICONS[kind] ?? "◆";
}

/** artifactGroupKey is the key an artifact's project group is saved and listed under: its project dir, else its name, else "". */
export function artifactGroupKey(a) {
  return a.project_dir || a.project || "";
}

/** ARTIFACT_OTHER is the name of the last group, for artifacts with no project. */
export const ARTIFACT_OTHER = "Other";

/**
 * groupArtifacts groups a list by project, keeping list order inside a group
 * (the server's saved order). Groups follow the saved group order of the fleet
 * (fleetGroups, as served, already ordered); projects the fleet does not know
 * follow, by name, and artifacts with no project are the last group, "Other".
 * Each group is {key, name, items, fleetKey}: fleetKey is the fleet group's
 * key when the project is one the fleet lists (the only ones whose position
 * can be saved), else "".
 */
export function groupArtifacts(list, fleetGroups = []) {
  const byKey = new Map();
  for (const a of list ?? []) {
    const key = artifactGroupKey(a);
    if (!byKey.has(key)) {
      const name = key === "" ? ARTIFACT_OTHER : a.project || a.project_dir.split("/").filter(Boolean).pop() || ARTIFACT_OTHER;
      byKey.set(key, { key, name, items: [], fleetKey: "" });
    }
    byKey.get(key).items.push(a);
  }
  const groups = [...byKey.values()];
  const rank = new Map();
  (fleetGroups ?? []).forEach((g, i) => {
    for (const k of [g.key, g.dir]) if (k && !rank.has(k)) rank.set(k, { i, fleetKey: g.key ?? "" });
  });
  for (const g of groups) g.fleetKey = g.key === "" ? "" : (rank.get(g.key)?.fleetKey ?? "");
  const pos = (g) => rank.get(g.key)?.i ?? Number.MAX_SAFE_INTEGER;
  return groups
    .map((g, i) => ({ g, i }))
    .sort((a, b) => (a.g.key === "") - (b.g.key === "") || pos(a.g) - pos(b.g) || a.g.name.localeCompare(b.g.name) || a.i - b.i)
    .map((d) => d.g);
}

/**
 * mergeArtifactOrder arranges items (a group's artifacts as served) by ids,
 * the order just dropped: artifacts not in ids come first in their incoming
 * order, then ids' order; ids that are not in items are dropped. It is the
 * server's merge (artifacts.ApplyOrder), so the optimistic view matches.
 */
export function mergeArtifactOrder(items, ids) {
  const byId = new Map(items.map((a) => [a.id, a]));
  const saved = new Set(ids);
  const out = items.filter((a) => !saved.has(a.id));
  for (const id of ids) {
    if (byId.has(id)) {
      out.push(byId.get(id));
      byId.delete(id);
    }
  }
  return out;
}

/** ARTIFACT_ORDER_PATH is the write route that saves one project's artifact order. */
export const ARTIFACT_ORDER_PATH = "/v1/artifacts/order";

/** buildArtifactOrderRequest saves ids as the order of project (a group key). */
export function buildArtifactOrderRequest(project, ids) {
  return { method: "POST", path: ARTIFACT_ORDER_PATH, body: { project, ids } };
}

/**
 * artifactGroupMove moves the group with key to slot (an index among the
 * other groups, "Other" always staying last) and returns the keys to save:
 * the fleet keys of the groups the fleet lists, in the new order. null when
 * nothing moves or the group cannot be placed (no fleet key).
 */
export function artifactGroupMove(groups, key, slot) {
  const g = groups.find((x) => x.key === key);
  if (!g || !g.fleetKey) return null;
  const movable = groups.filter((x) => x.key !== "").map((x) => x.key);
  const to = Math.min(slot, movable.length - 1);
  const next = moveKey(movable, key, to);
  if (next.every((k, i) => k === movable[i])) return null;
  return next.map((k) => groups.find((x) => x.key === k).fleetKey).filter(Boolean);
}

/** artifactSubline is the muted line under a title: the description, else the entry file name. */
export function artifactSubline(a) {
  return (a.description || "").trim() || a.entry || "";
}

/** artifactRevBadge is the "rev 3" badge text; a first revision carries no news. */
export function artifactRevBadge(a) {
  const n = a.latest || a.rev_count || 0;
  return n > 1 ? `rev ${n}` : "";
}

/** ARTIFACT_COLLAPSE_KEY is the localStorage key of the folded project groups. */
export const ARTIFACT_COLLAPSE_KEY = "agentctl.artifacts.collapsed";

/** loadCollapsedSet reads a persisted Set of strings; anything unusable is an empty set. */
export function loadCollapsedSet(key, storage = globalThis.localStorage) {
  try {
    const v = JSON.parse(storage.getItem(key) ?? "[]");
    return new Set(Array.isArray(v) ? v.filter((k) => typeof k === "string") : []);
  } catch {
    return new Set();
  }
}

/** saveCollapsedSet persists set; storage may be unavailable (private mode), then folds last until reload. */
export function saveCollapsedSet(key, set, storage = globalThis.localStorage) {
  try {
    storage.setItem(key, JSON.stringify([...set]));
  } catch {
    // nothing to do
  }
}

/** SETTLED_TTL_MS is how long a deleted id is filtered out of fetched lists. */
export const SETTLED_TTL_MS = 10000;

/**
 * dropSettled removes from list the artifacts whose delete just succeeded
 * (settled: id -> ms), so a refetch that started before the DELETE finished
 * cannot bring the row back. Entries older than ttl are forgotten.
 */
export function dropSettled(list, settled, now = Date.now(), ttl = SETTLED_TTL_MS) {
  for (const [id, at] of settled) if (now - at > ttl) settled.delete(id);
  return settled.size === 0 ? list : list.filter((a) => !settled.has(a.id));
}

/** UNDO_MS is how long a swiped-away artifact can be brought back before its DELETE is sent. */
export const UNDO_MS = 5000;

/**
 * createDeleteQueue holds deletes back for an undo window. add(id, item)
 * starts the countdown; when it expires commit(item) is called (a promise;
 * the id stays in has() until it settles, so a refetch cannot resurrect the
 * row). undo(id) cancels one that has not expired; flush() commits every
 * waiting one now (leaving the page). onSettle(id, item, err) reports each
 * commit's outcome (err null on success).
 */
export function createDeleteQueue({ commit, onSettle = () => {}, ms = UNDO_MS, setTimer = setTimeout, clearTimer = clearTimeout }) {
  const waiting = new Map(); // id -> { item, timer }
  const inflight = new Set();
  const run = async (id, item) => {
    inflight.add(id);
    let err = null;
    try {
      await commit(item);
    } catch (e) {
      err = e ?? new Error("delete failed");
    }
    inflight.delete(id);
    onSettle(id, item, err);
  };
  const fire = (id) => {
    const w = waiting.get(id);
    if (!w) return Promise.resolve();
    clearTimer(w.timer);
    waiting.delete(id);
    return run(id, w.item);
  };
  return {
    add(id, item) {
      if (waiting.has(id) || inflight.has(id)) return;
      waiting.set(id, { item, timer: setTimer(() => fire(id), ms) });
    },
    undo(id) {
      const w = waiting.get(id);
      if (!w) return false;
      clearTimer(w.timer);
      waiting.delete(id);
      return true;
    },
    /** has: id is waiting out its undo window or its DELETE is in flight, so its row stays hidden. */
    has: (id) => waiting.has(id) || inflight.has(id),
    flush: () => Promise.all([...waiting.keys()].map(fire)),
    waiting: () => [...waiting.keys()],
  };
}

/** artifactWindowLive finds the live fleet window an artifact came from, or null. */
export function artifactWindowLive(a, fleetGroups = []) {
  if (!a?.window_id || !a?.session) return null;
  const g = (fleetGroups ?? []).find((x) => x.session === a.session);
  return g?.windows?.find((w) => w.window_id === a.window_id) ?? null;
}

/** artifactRowMeta is the muted line under a title: "pin · 3 revs · 5m ago". */
export function artifactRowMeta(a, now = Date.now()) {
  const parts = [];
  if (a.pinned) parts.push("pin");
  if (a.rev_count > 1) parts.push(`${a.rev_count} revs`);
  const ago = formatAgo(a.updated, now);
  if (ago) parts.push(ago);
  return parts.join(" · ");
}

/** artifactRevLabel labels a revision picker entry: "v2 · 5m ago · note". */
export function artifactRevLabel(r, now = Date.now()) {
  return [`v${r.n}`, formatAgo(r.created, now), r.note].filter(Boolean).join(" · ");
}

/** artifactRevPill is the closed picker: "v2 ▾", or "v1 of 2 ▾" when off the latest. */
export function artifactRevPill(n, latest, total) {
  return n === latest ? `v${n} ▾` : `v${n} of ${total} ▾`;
}

/** artifactOrigin is the sheet's origin line: "shop \u203A designer \u00B7 a3f9" (the handle of its live window, when it has one). */
export function artifactOrigin(a, live = null) {
  return [projectAgent(a.project, a.agent), live?.handle].filter(Boolean).join(" \u00B7 ");
}

// ---- artifact feedback ----

/** ARTIFACT_FEEDBACK_TYPE is the postMessage type an artifact sends to propose feedback. */
export const ARTIFACT_FEEDBACK_TYPE = "agentctl:feedback";
/** ARTIFACT_FEEDBACK_MAX caps a comment (server: 4000 characters). */
export const ARTIFACT_FEEDBACK_MAX = 4000;

/**
 * artifactFeedbackFrom filters a window "message" event from the artifact's
 * iframe. It returns the proposed text (trimmed, capped at
 * ARTIFACT_FEEDBACK_MAX characters) only when the event came from frameWindow
 * itself and carries {type: "agentctl:feedback", text: <non-empty string>};
 * otherwise null. The caller must only prefill the composer with it: agent-
 * authored content never sends a comment on its own.
 */
export function artifactFeedbackFrom(event, frameWindow) {
  if (!event || !frameWindow || event.source !== frameWindow) return null;
  const d = event.data;
  if (!d || typeof d !== "object" || d.type !== ARTIFACT_FEEDBACK_TYPE || typeof d.text !== "string") return null;
  const text = [...d.text.trim()].slice(0, ARTIFACT_FEEDBACK_MAX).join("").trim();
  return text || null;
}

/** ARTIFACT_CONTEXT_TITLE_MAX caps the title quoted in an artifact's context paragraph. */
export const ARTIFACT_CONTEXT_TITLE_MAX = 120;

/**
 * artifactContextParagraph is the context line "New session" appends to the
 * Dispatch prompt: the artifact's title (control characters and newlines
 * folded to spaces, double quotes to single, capped), id and revision, and
 * how to read it. The id is a capability, so this text only ever lives in the
 * client-side hash and the prompt box the person can read and edit.
 */
export function artifactContextParagraph(a, rev) {
  const title = [...String(a?.title ?? "").replace(/[\p{Cc}\p{Cf}\u2028\u2029]+/gu, " ").replace(/"/g, "'").replace(/\s+/g, " ").trim()]
    .slice(0, ARTIFACT_CONTEXT_TITLE_MAX)
    .join("")
    .trim();
  const n = rev || a?.latest;
  return `Context: artifact "${title}" (id ${a?.id}${n ? `, rev ${n}` : ""}). Read it with: agentctl artifact show ${a?.id}`;
}

/** artifactDispatchHash is the Dispatch route for "New session" from artifact a at revision rev. */
export function artifactDispatchHash(a, rev) {
  return dispatchHash(a?.project_dir || "", artifactContextParagraph(a, rev));
}

/**
 * dispatchPromptPrefill is the prompt box's starting text for a route context:
 * two blank lines (room for the person's own words) then the context.
 */
export function dispatchPromptPrefill(context) {
  return context ? `\n\n${context}` : "";
}

/**
 * dispatchPromptReady is true when the prompt holds something besides the
 * untouched context paragraph: the person's own words are required.
 */
export function dispatchPromptReady(text, context = "") {
  const t = String(text ?? "").trim();
  return t !== "" && t !== String(context ?? "").trim();
}

/** agentHint is the one-line hint under the agent picker: what mode this agent starts. */
export function agentHint(agent, orchestrators) {
  if (!agent) return "";
  return orchestrators.has(agent) ? "Conversation: starts an interactive session with your prompt as its first message" : "Worker (opens a PR)";
}

/** artifactCommentToast is the toast for a POST …/comments response: [message, kind]. */
export function artifactCommentToast(res) {
  switch (res?.delivery) {
    case "delivered":
      return ["Sent to the agent", "info"];
    case "queued":
      return ["Queued: the agent is working and will see it next", "info"];
    default: {
      const why = res?.reason ? `: ${res.reason}` : "";
      return [`Saved, not delivered${why}`, "info"];
    }
  }
}

/** artifactCommentStatus labels a stored comment's status for the list. */
export function artifactCommentStatus(c) {
  switch (c?.status) {
    case "delivered":
      return "sent";
    case "queued":
      return "queued";
    default:
      return "not delivered";
  }
}

// ---- artifact PDF export ----

/** artifactPdfPath is the PDF route of revision rev (a number; never "latest", so the file matches what is on screen). */
export function artifactPdfPath(id, rev) {
  return `/v1/artifacts/${encodeURIComponent(id)}/pdf?rev=${encodeURIComponent(rev)}`;
}

/** artifactPdfLabel is the sheet button: "View PDF (v2)". */
export function artifactPdfLabel(rev) {
  return `View PDF (v${rev})`;
}

/**
 * pdfFilename reads the file name from a Content-Disposition header: the
 * RFC 8187 filename* when present and decodable, else filename, else
 * fallback. Path separators never survive.
 */
export function pdfFilename(disposition, fallback = "artifact.pdf") {
  const d = disposition ?? "";
  let name = "";
  const star = /filename\*\s*=\s*UTF-8''([^;]+)/i.exec(d);
  if (star) {
    try {
      name = decodeURIComponent(star[1].trim());
    } catch {
      name = "";
    }
  }
  if (!name) {
    const plain = /filename\s*=\s*"([^"]*)"/i.exec(d) ?? /filename\s*=\s*([^;\s]+)/i.exec(d);
    name = plain ? plain[1] : "";
  }
  name = name.replace(/[/\\\u0000-\u001f]/g, "-").trim();
  if (!name) return fallback;
  // iOS picks the share sheet's actions by type and name: always .pdf.
  return /\.pdf$/i.test(name) ? name : `${name}.pdf`;
}

/**
 * pdfSharePayload is what navigator.share gets for a PDF: the file and
 * nothing else. On iOS a title or text next to the files makes the share
 * sheet treat the share as text, and it drops the file actions (Save to
 * Files, Print, open in another app).
 */
export function pdfSharePayload(file) {
  return { files: [file] };
}

/**
 * pdfFileProblem checks a file before it is shared or downloaded: it must be
 * application/pdf, named *.pdf, not empty, and its first bytes (head, a
 * Uint8Array of at least 5) must be "%PDF-". It returns "" when the file is
 * a PDF, else why not.
 */
export function pdfFileProblem(file, head) {
  if (!file || file.type !== "application/pdf") return "the server did not send a PDF";
  if (!/\.pdf$/i.test(file.name ?? "")) return "the file name does not end in .pdf";
  if (!(file.size > 0)) return "the PDF is empty";
  const magic = [0x25, 0x50, 0x44, 0x46, 0x2d]; // %PDF-
  if (!head || head.length < magic.length || magic.some((b, i) => head[i] !== b)) return "the server did not send a PDF";
  return "";
}

/**
 * pdfDelivery decides how the viewer's Share button hands over the PDF:
 * "share" (the share sheet: Save to Files, Print, AirDrop; an iOS home-screen
 * app cannot reliably download) when the browser can share the file, else
 * "download" (a blob URL and <a download>). nav is navigator.
 */
export function pdfDelivery(nav, file) {
  try {
    if (typeof nav?.share === "function" && nav.canShare?.(pdfSharePayload(file))) return "share";
  } catch {
    // canShare throws on some browsers for unsupported input
  }
  return "download";
}

/** pdfPageCountLabel is the viewer header's page count: "1 page", "12 pages", "" while unknown. */
export function pdfPageCountLabel(n) {
  if (!(n > 0)) return "";
  return n === 1 ? "1 page" : `${n} pages`;
}

/**
 * pdfFitScale is the PDF.js scale that makes a page of pageWidth points as
 * wide as avail CSS pixels (times zoom). 0 when either is unusable.
 */
export function pdfFitScale(pageWidth, avail, zoom = 1) {
  if (!(pageWidth > 0) || !(avail > 0) || !(zoom > 0)) return 0;
  return (avail / pageWidth) * zoom;
}

/** pdfClampZoom keeps a pinch zoom within [1, 5]; 1 (the fit) for anything that is not a number. */
export function pdfClampZoom(z) {
  if (!Number.isFinite(z)) return 1;
  return Math.min(5, Math.max(1, z));
}

/**
 * pdfCanvasDensity is the pixels per CSS pixel to draw a page at: the device
 * pixel ratio, lowered when the canvas (cssW x cssH CSS pixels) would exceed
 * maxPixels (iOS refuses canvases above about 16.7 million pixels, and big
 * ones cost memory), never below 1.
 */
export function pdfCanvasDensity(dpr, cssW, cssH, maxPixels = 16_000_000) {
  const want = dpr > 0 ? dpr : 1;
  if (!(cssW > 0) || !(cssH > 0)) return want;
  const cap = Math.sqrt(maxPixels / (cssW * cssH));
  return Math.max(1, Math.min(want, cap));
}

/**
 * pdfPagesToDraw picks which pages (0-based) of a count-page document should
 * hold a drawn canvas: the visible ones (a Set of indexes) plus keep pages
 * either side of them. Everything else is freed. With nothing visible yet it
 * draws the first keep+1 pages.
 */
export function pdfPagesToDraw(visible, count, keep = 1) {
  const want = new Set();
  const seen = [...visible].filter((i) => i >= 0 && i < count);
  if (seen.length === 0) {
    for (let i = 0; i <= keep && i < count; i++) want.add(i);
    return want;
  }
  const lo = Math.max(0, Math.min(...seen) - keep);
  const hi = Math.min(count - 1, Math.max(...seen) + keep);
  for (let i = lo; i <= hi; i++) want.add(i);
  return want;
}

// --- Recently closed (GET /v1/closed, POST /v1/closed/{handle}/resume) ---

/** CLOSED_PATH lists windows closed in the last 7 days, newest first. */
export const CLOSED_PATH = "/v1/closed";

/** CLOSED_GLYPH marks a closed row, as on the hub. */
export const CLOSED_GLYPH = "✗";

/** canResume reports whether a closed row offers resume: write and resume are on and the server says it can. */
export function canResume(item, features) {
  return Boolean(item?.resumable && item.handle) && hasFeature(features, "write") && hasFeature(features, "resume");
}

/** buildResumeRequest resumes a closed session by handle; the server resolves everything else. */
export function buildResumeRequest(handle) {
  return { method: "POST", path: `/v1/closed/${encodeURIComponent(handle)}/resume`, body: {} };
}

/** closedHeader is the section heading: "Recently closed (3)", or the bare name when there are none. */
export function closedHeader(n) {
  return n > 0 ? `Recently closed (${n})` : "Recently closed";
}

/** closedTitle is a closed row's title: the server's title, else its label, instance or agent. */
export function closedTitle(item) {
  for (const s of [item?.title, item?.label, item?.instance, item?.agent]) {
    const t = String(s ?? "").trim();
    if (t) return t;
  }
  return "closed agent";
}

/** closedMeta is the row's second line: "project · closed 2h ago". */
export function closedMeta(item, now = Date.now()) {
  const ago = formatAgo(item?.closed_at, now);
  return [item?.project ?? "", ago ? `closed ${ago}` : ""].filter(Boolean).join(" · ");
}

/**
 * closedNote is what a row says besides its title: "open again" for a
 * session open in a window, the server's reason when it cannot be resumed,
 * else "" (resume, when offered, is the row tap).
 */
export function closedNote(item) {
  if (item?.live) return "open again";
  if (!item?.resumable) return item?.reason || "cannot be resumed";
  return "";
}

/** closedPr is the row's PR link ({ href, text }), or null without an https PR URL. */
export function closedPr(item) {
  const href = safeHttpsUrl(item?.pr_url ?? "");
  if (!href) return null;
  return { href, text: item.pr_number ? `PR #${item.pr_number}` : "PR" };
}

/** closedResumeConfirm is the confirm sheet before a resume. */
export function closedResumeConfirm(item, now = Date.now()) {
  const who = [item?.agent, item?.project ? `in ${item.project}` : ""].filter(Boolean).join(" ");
  const ago = formatAgo(item?.closed_at, now);
  const lines = [who, ago ? `Closed ${ago}. The agent resumes its conversation in a new window.` : "The agent resumes its conversation in a new window."].filter(Boolean);
  return { title: `Resume ${closedTitle(item)}?`, lines, confirmLabel: "Resume" };
}

/** resumeTarget is where to go after a resume: the new window, else the fleet. */
export function resumeTarget(res) {
  return res?.session && res?.window_id ? windowHash(res.session, res.window_id) : "#/";
}

/** closedRowHref is the window a live closed row opens, else "". */
export function closedRowHref(item) {
  return item?.live && item.session && item.window_id ? windowHash(item.session, item.window_id) : "";
}

// "Open project" (openproject.js): the hub's "+ open" on the phone.

/** RECENT_PROJECTS_PATH lists the recent project dirs (GET). */
export const RECENT_PROJECTS_PATH = "/v1/projects/recent";

/** OPEN_RECENT_MAX is how many recent dirs the sheet lists at once, as the hub does. */
export const OPEN_RECENT_MAX = 8;

/** canOpenProject reports whether the fleet may offer "Open project" (write on, server has the route). */
export function canOpenProject(features) {
  return hasFeature(features, "write") && hasFeature(features, "open-project");
}

/** buildOpenProjectRequest builds POST /v1/projects/open for a typed or chosen dir. */
export function buildOpenProjectRequest(dir) {
  return { method: "POST", path: "/v1/projects/open", body: { dir: String(dir ?? "").trim() } };
}

/**
 * openPathProblem is the message for a path the server would refuse before
 * asking it, or "" when it may be sent: the server needs an absolute path or
 * one under ~/ (it checks existence itself).
 */
export function openPathProblem(text) {
  const p = String(text ?? "").trim();
  if (!p) return "Enter a project directory";
  if (p === "~" || p.startsWith("~/") || p.startsWith("/")) return "";
  if (p.startsWith("~")) return "Use ~/ or an absolute path";
  return "Use an absolute path, such as ~/code/project";
}

/**
 * filterRecentProjects is the recent entries matching query (a
 * case-insensitive substring of the dir or its label), at most max. An empty
 * query lists the first max.
 */
export function filterRecentProjects(dirs, query, max = OPEN_RECENT_MAX) {
  const q = String(query ?? "").trim().toLowerCase();
  const out = [];
  for (const d of dirs ?? []) {
    if (!d || !d.dir) continue;
    if (q && !d.dir.toLowerCase().includes(q) && !(d.label ?? "").toLowerCase().includes(q)) continue;
    out.push(d);
    if (out.length === max) break;
  }
  return out;
}

/** openProjectToast is the toast after an open: started, or already running. */
export function openProjectToast(res) {
  const name = res?.session || tildePath(res?.dir) || "the project";
  return res?.running ? `${name} is already running` : `Started ${name}`;
}

// ---- artifact manage view ----

/** MANAGE_SORTS are the sort keys of the manage view; the first is the default. */
export const MANAGE_SORTS = ["updated", "title", "size", "project"];
/** MANAGE_KINDS are the kind chips. */
export const MANAGE_KINDS = ["html", "markdown", "image", "text"];
/** MANAGE_AGES are the "older than" choices in days; 0 is any age. */
export const MANAGE_AGES = [0, 1, 7, 30];
/** MANAGE_OTHER is the project select value of the artifacts with no project. */
export const MANAGE_OTHER = "~other";
/** BULK_DELETE_MAX is the most ids one POST /v1/artifacts/delete takes. */
export const BULK_DELETE_MAX = 500;
/** BULK_PIN_CONCURRENCY is how many pin requests run at once. */
export const BULK_PIN_CONCURRENCY = 4;

/** manageDefaults is the filter state with nothing set. */
export function manageDefaults() {
  return { q: "", project: "", kinds: [], age: 0, pinned: "", sort: "updated" };
}

/** parseManageQuery reads the hash query of #/artifacts/manage; anything unusable falls back to the default. */
export function parseManageQuery(query = "") {
  const p = new URLSearchParams(query);
  const s = manageDefaults();
  s.q = (p.get("q") ?? "").slice(0, 200);
  s.project = p.get("project") ?? "";
  s.kinds = (p.get("kind") ?? "").split(",").filter((k) => MANAGE_KINDS.includes(k));
  const age = Number(p.get("age"));
  s.age = MANAGE_AGES.includes(age) ? age : 0;
  const pinned = p.get("pinned");
  s.pinned = pinned === "pinned" || pinned === "unpinned" ? pinned : "";
  const sort = p.get("sort");
  s.sort = MANAGE_SORTS.includes(sort) ? sort : "updated";
  return s;
}

/** serializeManageQuery is the query string (no "?") of state; defaults are left out. */
export function serializeManageQuery(state) {
  const p = new URLSearchParams();
  if (state.q) p.set("q", state.q);
  if (state.project) p.set("project", state.project);
  if (state.kinds?.length) p.set("kind", MANAGE_KINDS.filter((k) => state.kinds.includes(k)).join(","));
  if (state.age) p.set("age", String(state.age));
  if (state.pinned) p.set("pinned", state.pinned);
  if (state.sort && state.sort !== "updated") p.set("sort", state.sort);
  return p.toString();
}

/** manageHash is the route of the manage view for state. */
export function manageHash(state = manageDefaults()) {
  const q = serializeManageQuery(state);
  return `#/artifacts/manage${q ? `?${q}` : ""}`;
}

/** manageFiltered reports whether any filter (not the sort) is set. */
export function manageFiltered(state) {
  return Boolean(state.q || state.project || state.kinds?.length || state.age || state.pinned);
}

/** manageProjects lists the project choices of list: {value, name}, in group order. */
export function manageProjects(list, fleetGroups = []) {
  return groupArtifacts(list, fleetGroups).map((g) => ({ value: g.key === "" ? MANAGE_OTHER : g.key, name: g.name }));
}

/** filterArtifactsManage applies the manage filters to list. */
export function filterArtifactsManage(list, state, now = Date.now()) {
  const q = (state.q ?? "").trim().toLowerCase();
  const cutoff = state.age ? now - state.age * 86400000 : 0;
  return (list ?? []).filter((a) => {
    if (q && ![a.title, a.description, a.agent, a.project].some((f) => (f ?? "").toLowerCase().includes(q))) return false;
    if (state.project && artifactGroupKey(a) !== (state.project === MANAGE_OTHER ? "" : state.project)) return false;
    if (state.kinds?.length && !state.kinds.includes(a.kind)) return false;
    if (cutoff && !(new Date(a.updated).getTime() < cutoff)) return false;
    if (state.pinned === "pinned" && !a.pinned) return false;
    if (state.pinned === "unpinned" && a.pinned) return false;
    return true;
  });
}

/** sortArtifactsManage returns a sorted copy: updated newest first, title A-Z, size largest first, project (A-Z, then newest). */
export function sortArtifactsManage(list, sort = "updated") {
  const time = (a) => new Date(a.updated).getTime() || 0;
  const byTime = (a, b) => time(b) - time(a);
  const by = {
    updated: byTime,
    title: (a, b) => (a.title ?? "").localeCompare(b.title ?? "") || byTime(a, b),
    size: (a, b) => (b.size ?? 0) - (a.size ?? 0) || byTime(a, b),
    project: (a, b) => (a.project ?? "").localeCompare(b.project ?? "") || byTime(a, b),
  };
  return [...(list ?? [])].sort(by[sort] ?? byTime);
}

/**
 * manageGroups groups the (already filtered) list by project with each
 * group's size and sorted items. Group order is the Artifacts tab's, except
 * sort=project, which orders groups by name ("Other" last).
 */
export function manageGroups(list, state, fleetGroups = []) {
  let groups = groupArtifacts(sortArtifactsManage(list, state.sort), state.sort === "project" ? [] : fleetGroups);
  groups = groups.map((g) => ({ ...g, size: g.items.reduce((n, a) => n + (a.size ?? 0), 0) }));
  return groups;
}

/** formatSize is bytes as "340 B", "12 KB" or "1.2 MB" (powers of 1024, one decimal under 10). */
export function formatSize(n) {
  if (!Number.isFinite(n) || n < 0) return "";
  if (n < 1024) return `${Math.round(n)} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let v = n / 1024;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  const r = v < 10 ? Math.round(v * 10) / 10 : Math.round(v);
  return `${r} ${units[i]}`;
}

/** pruneSelection keeps the selected ids that are in visible (the artifacts on screen). */
export function pruneSelection(selected, visible) {
  const ids = new Set(visible.map((a) => a.id));
  return new Set([...selected].filter((id) => ids.has(id)));
}

/** selectionState is "none", "some" or "all" for items against the selected ids; no items is "none". */
export function selectionState(items, selected) {
  const n = items.filter((a) => selected.has(a.id)).length;
  if (n === 0) return "none";
  return n === items.length ? "all" : "some";
}

/** toggleAll selects every item (any not selected yet) or, when all are selected, deselects them; returns a new Set. */
export function toggleAll(items, selected) {
  const next = new Set(selected);
  const all = items.length > 0 && items.every((a) => next.has(a.id));
  for (const a of items) {
    if (all) next.delete(a.id);
    else next.add(a.id);
  }
  return next;
}

/** bulkDeleteConfirm is the confirm sheet text for deleting items: {title, lines}. */
export function bulkDeleteConfirm(items) {
  const n = items.length;
  const pinned = items.filter((a) => a.pinned).length;
  const lines = [];
  if (pinned) lines.push(`${pinned} ${pinned === 1 ? "is" : "are"} pinned.`);
  const shown = items.slice(0, 5).map((a) => `• ${a.title}`);
  if (n > shown.length) shown.push(`… and ${n - shown.length} more`);
  lines.push(shown.join("\n"));
  lines.push("Deleting removes them and all their revisions from this machine. This cannot be undone.");
  return { title: `Delete ${n} artifact${n === 1 ? "" : "s"}?`, lines };
}

/** chunkIds splits ids into runs of at most size, for the 500-id route limit. */
export function chunkIds(ids, size = BULK_DELETE_MAX) {
  const out = [];
  for (let i = 0; i < ids.length; i += size) out.push(ids.slice(i, i + size));
  return out;
}

/** mergeBulkResults adds up the {deleted, missing, failed} answers of several delete calls. */
export function mergeBulkResults(results) {
  const out = { deleted: [], missing: [], failed: [] };
  for (const r of results) {
    out.deleted.push(...(r?.deleted ?? []));
    out.missing.push(...(r?.missing ?? []));
    out.failed.push(...(r?.failed ?? []));
  }
  return out;
}

/** bulkDeleteToast is the toast of a bulk delete result: [text, kind]. Ids already gone count as deleted. */
export function bulkDeleteToast(res) {
  const gone = res.deleted.length + res.missing.length;
  const failed = res.failed.length;
  if (!failed) return [`Deleted ${gone}`, "info"];
  return [`Deleted ${gone}, ${failed} failed`, "error"];
}

/** runPool runs fn over items with at most limit in flight; resolves to [{item, error}] for the failures. */
export async function runPool(items, limit, fn) {
  const failures = [];
  let next = 0;
  const worker = async () => {
    while (next < items.length) {
      const item = items[next++];
      try {
        await fn(item);
      } catch (error) {
        failures.push({ item, error });
      }
    }
  };
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, worker));
  return failures;
}

/** renameBody is the PATCH body for a rename: only the fields that changed. */
export function renameBody(a, title, description) {
  const body = {};
  if (title.trim() !== a.title) body.title = title.trim();
  if (description !== (a.description ?? "")) body.description = description;
  return body;
}
