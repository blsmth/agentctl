// Artifacts "Manage" view (#/artifacts/manage): search, filter, sort, select
// many, bulk delete, bulk pin and rename. The pure parts (filtering, sorting,
// selection, the hash query) live in logic.js; this file draws and wires them.
// One DOM serves both layouts: app.css turns a row into a table row at 900px
// and up and into a card below it.
import { ApiError, api, get } from "./api.js";
import {
  BULK_DELETE_MAX,
  BULK_PIN_CONCURRENCY,
  MANAGE_AGES,
  MANAGE_KINDS,
  MANAGE_SORTS,
  artifactHash,
  artifactIcon,
  artifactRevBadge,
  bulkDeleteConfirm,
  bulkDeleteToast,
  chunkIds,
  filterArtifactsManage,
  formatAgo,
  formatSize,
  manageFiltered,
  manageGroups,
  manageHash,
  manageProjects,
  mergeBulkResults,
  pruneSelection,
  renameBody,
  runPool,
  selectionState,
  toggleAll,
} from "./logic.js";
import { actionToast, clear, confirmSheet, h, toast } from "./ui.js";

const enc = encodeURIComponent;
const REFRESH_DEBOUNCE_MS = 300;
const SEARCH_DEBOUNCE_MS = 150;
const POLL_MS = 30000;
const NARROW = "(max-width: 899px)";

const errText = (e) => (e instanceof Error ? e.message : String(e));
const narrow = () => globalThis.matchMedia?.(NARROW).matches ?? false;
const AGE_LABELS = { 0: "Any age", 1: "Older than 1 day", 7: "Older than 7 days", 30: "Older than 30 days" };
const SORT_LABELS = { updated: "Updated", title: "Title", size: "Size", project: "Project" };

/** sheet opens a bottom sheet with the given content and returns {close}; it also closes on navigation. */
function sheet(label, ...content) {
  const close = () => {
    removeEventListener("hashchange", close);
    overlay.remove();
  };
  addEventListener("hashchange", close, { once: true });
  const overlay = h(
    "div",
    { class: "overlay", onclick: (e) => e.target === overlay && close() },
    h("div", { class: "sheet artifact-sheet", role: "dialog", "aria-modal": "true", "aria-label": label }, ...content),
  );
  document.body.append(overlay);
  return { close, overlay };
}

/**
 * renameSheet edits an artifact's title and description (PATCH). a is any
 * list or detail item; onSaved gets the server's updated item. A 400's
 * message shows inline and keeps the sheet open.
 */
export function renameSheet(a, onSaved) {
  const title = h("input", { type: "text", class: "manage-input", value: a.title, maxlength: "200", "aria-label": "Title", autocomplete: "off" });
  const desc = h("textarea", { rows: 4, maxlength: "2000", "aria-label": "Description", placeholder: "Description (optional)" });
  desc.value = a.description ?? "";
  const err = h("p", { class: "sheet-error", hidden: true });
  let busy = false;
  const save = h("button", { class: "btn primary", type: "button", onclick: submit }, "Save");
  const s = sheet("Rename artifact", h("h2", {}, "Rename"), title, desc, err, h("div", { class: "row" }, h("button", { class: "btn", type: "button", onclick: () => s.close() }, "Cancel"), save));
  async function submit() {
    if (busy) return;
    const body = renameBody(a, title.value, desc.value);
    if (!title.value.trim()) {
      err.textContent = "The title cannot be empty";
      err.hidden = false;
      return;
    }
    if (Object.keys(body).length === 0) {
      s.close();
      return;
    }
    busy = true;
    save.disabled = true;
    err.hidden = true;
    try {
      const updated = await api("PATCH", `/v1/artifacts/${enc(a.id)}`, body);
      s.close();
      toast("Renamed");
      onSaved?.(updated);
    } catch (e) {
      busy = false;
      save.disabled = false;
      err.textContent = e instanceof ApiError && e.status === 404 ? "This artifact no longer exists" : errText(e);
      err.hidden = false;
    }
  }
  title.addEventListener("keydown", (e) => e.key === "Enter" && submit());
  title.focus();
  title.select();
}

export function mountManage(root, ctx, route) {
  let state = route.state;
  let data = null;
  let disposed = false;
  let selected = new Set();
  let visible = []; // filtered artifacts on screen
  const collapsed = new Set();

  const status = h("p", { class: "muted pad", hidden: true });
  const list = h("div", { class: "manage-list", "aria-live": "polite" });
  const count = h("span", { class: "muted manage-count" });
  const clearLink = h("button", { class: "btn-text", type: "button", hidden: true, onclick: () => setState({ ...state, q: "", project: "", kinds: [], age: 0, pinned: "" }, true) }, "Clear");
  const bar = h("div", { class: "manage-actions", hidden: true });

  const search = h("input", {
    type: "search",
    class: "manage-input manage-search",
    placeholder: "Search title, description, agent, project",
    "aria-label": "Search artifacts",
    value: state.q,
    autocomplete: "off",
    oninput: () => searchDebounced(),
  });
  const searchDebounced = (() => {
    let t = null;
    return () => {
      clearTimeout(t);
      t = setTimeout(() => setState({ ...state, q: search.value.trim() }), SEARCH_DEBOUNCE_MS);
    };
  })();
  const projectSel = h("select", { "aria-label": "Project", onchange: () => setState({ ...state, project: projectSel.value }) });
  const ageSel = h(
    "select",
    { "aria-label": "Age", onchange: () => setState({ ...state, age: Number(ageSel.value) }) },
    ...MANAGE_AGES.map((d) => h("option", { value: d }, AGE_LABELS[d])),
  );
  const pinSel = h(
    "select",
    { "aria-label": "Pinned", onchange: () => setState({ ...state, pinned: pinSel.value }) },
    h("option", { value: "" }, "Pinned or not"),
    h("option", { value: "pinned" }, "Pinned"),
    h("option", { value: "unpinned" }, "Unpinned"),
  );
  const sortSel = h(
    "select",
    { "aria-label": "Sort", onchange: () => setState({ ...state, sort: sortSel.value }) },
    ...MANAGE_SORTS.map((s) => h("option", { value: s }, `Sort: ${SORT_LABELS[s]}`)),
  );
  const chips = h(
    "div",
    { class: "manage-chips", role: "group", "aria-label": "Kind" },
    ...MANAGE_KINDS.map((k) =>
      h("button", { class: "chip manage-chip", type: "button", "data-kind": k, "aria-pressed": "false", onclick: () => toggleKind(k) }, `${artifactIcon(k)} ${k}`),
    ),
  );
  const selectAll = h("input", { type: "checkbox", "aria-label": "Select all visible", onchange: () => setSelected(toggleAll(visible, selected)) });

  root.append(
    h("header", { class: "bar" }, h("a", { class: "btn icon", href: "#/artifacts", "aria-label": "Back to artifacts" }, "‹"), h("h1", {}, "Manage artifacts")),
    h(
      "div",
      { class: "manage-toolbar" },
      search,
      h("div", { class: "manage-filters" }, projectSel, ageSel, pinSel, sortSel),
      chips,
      h("div", { class: "manage-meta" }, h("label", { class: "manage-all" }, selectAll, " Select all visible"), count, clearLink),
    ),
    status,
    list,
    bar,
  );
  document.body.classList.add("manage-open");

  function toggleKind(k) {
    const kinds = state.kinds.includes(k) ? state.kinds.filter((x) => x !== k) : [...state.kinds, k];
    setState({ ...state, kinds });
  }

  /** setState stores the filters in the hash without adding history entries (reload keeps them). */
  function setState(next, syncSearch = false) {
    state = next;
    if (syncSearch) search.value = state.q;
    history.replaceState(null, "", manageHash(state));
    render();
  }

  function setSelected(next) {
    selected = next;
    render();
  }

  function toggleOne(id) {
    const next = new Set(selected);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    setSelected(next);
  }

  const byId = (id) => data?.find((a) => a.id === id);
  const selectedItems = () => visible.filter((a) => selected.has(a.id));

  /** removeIds deletes ids server-side (chunked) and reports the outcome; no undo. */
  async function removeIds(ids) {
    const results = [];
    for (const chunk of chunkIds(ids, BULK_DELETE_MAX)) {
      try {
        results.push(await api("POST", "/v1/artifacts/delete", { ids: chunk }));
      } catch (e) {
        results.push({ failed: chunk.map((id) => ({ id, error: errText(e) })) });
      }
    }
    const res = mergeBulkResults(results);
    const gone = new Set([...res.deleted, ...res.missing]);
    if (data) data = data.filter((a) => !gone.has(a.id));
    selected = new Set([...selected].filter((id) => !gone.has(id)));
    const [msg, kind] = bulkDeleteToast(res);
    if (res.failed.length > 0) {
      actionToast(msg, "Details", () => failureSheet(res.failed), 9000);
    } else {
      toast(msg, kind);
    }
    if (!disposed) render();
  }

  function failureSheet(failed) {
    const s = sheet(
      "Delete failures",
      h("h2", {}, `${failed.length} could not be deleted`),
      ...failed.map((f) => h("p", { class: "manage-fail" }, `${byId(f.id)?.title ?? f.id}: ${f.error}`)),
      h("button", { class: "btn", type: "button", onclick: () => s.close() }, "Close"),
    );
  }

  async function deleteItems(items) {
    if (items.length === 0) return;
    const c = bulkDeleteConfirm(items);
    const ok = await confirmSheet({ title: c.title, lines: c.lines, confirmLabel: "Delete", danger: true });
    if (!ok || disposed) return;
    await removeIds(items.map((a) => a.id));
  }

  async function pinItems(items, pinned) {
    const todo = items.filter((a) => Boolean(a.pinned) !== pinned);
    if (todo.length === 0) return;
    const failures = await runPool(todo, BULK_PIN_CONCURRENCY, async (a) => {
      await api("POST", `/v1/artifacts/${enc(a.id)}/pin`, { pinned });
      a.pinned = pinned;
    });
    const done = todo.length - failures.length;
    if (failures.length) toast(`${pinned ? "Pinned" : "Unpinned"} ${done}, ${failures.length} failed: ${errText(failures[0].error)}`, "error");
    else toast(`${pinned ? "Pinned" : "Unpinned"} ${done}`);
    if (!disposed) {
      render();
      load();
    }
  }

  function rowMenu(a) {
    const s = sheet(
      `Actions for ${a.title}`,
      h("h2", {}, a.title),
      h("a", { class: "btn", href: artifactHash(a.id), onclick: () => s.close() }, "Open"),
      h("a", { class: "btn", href: a.raw_url, target: "_blank", rel: "noopener noreferrer", onclick: () => s.close() }, "Open in new tab ↗"),
      ctx.hasFeature("artifact-edit") ? h("button", { class: "btn", type: "button", onclick: () => { s.close(); renameSheet(a, () => load()); } }, "Rename") : null,
      h("button", { class: "btn danger", type: "button", onclick: () => { s.close(); deleteItems([a]); } }, "Delete"),
      h("button", { class: "btn", type: "button", onclick: () => s.close() }, "Close"),
    );
  }

  function row(a) {
    const on = selected.has(a.id);
    const rev = artifactRevBadge(a);
    const box = h("input", { type: "checkbox", class: "manage-check", checked: on, "aria-label": `Select ${a.title}`, onchange: () => toggleOne(a.id) });
    const title = h(
      "a",
      {
        class: "manage-title",
        href: artifactHash(a.id),
        onclick: (e) => {
          // On a phone a tap selects; the ⋯ menu opens it.
          if (narrow()) {
            e.preventDefault();
            toggleOne(a.id);
          }
        },
      },
      a.title,
    );
    const el = h(
      "div",
      { class: `manage-row${on ? " selected" : ""}`, "data-id": a.id, role: "row" },
      h("span", { class: "manage-cell manage-sel" }, box),
      h("span", { class: `artifact-tile kind-${a.kind}`, role: "img", "aria-label": a.kind }, artifactIcon(a.kind)),
      h(
        "span",
        { class: "manage-cell manage-main" },
        h("span", { class: "manage-line" }, title, a.pinned ? h("span", { class: "artifact-pin", role: "img", "aria-label": "Pinned", title: "Pinned" }, "\u{1F4CC}") : null),
        a.description ? h("span", { class: "manage-desc" }, a.description) : null,
        h("span", { class: "manage-sub muted" }, [a.agent, rev, formatSize(a.size), formatAgo(a.updated)].filter(Boolean).join(" · ")),
      ),
      h("span", { class: "manage-cell manage-agent" }, a.agent ?? ""),
      h("span", { class: "manage-cell manage-revs" }, String(a.rev_count || a.latest || 1)),
      h("span", { class: "manage-cell manage-size" }, formatSize(a.size)),
      h("span", { class: "manage-cell manage-updated", title: a.updated ? new Date(a.updated).toLocaleString() : "" }, formatAgo(a.updated)),
      h(
        "button",
        {
          class: `btn icon manage-pin${a.pinned ? " on" : ""}`,
          type: "button",
          "aria-label": a.pinned ? `Unpin ${a.title}` : `Pin ${a.title}`,
          "aria-pressed": String(Boolean(a.pinned)),
          onclick: () => pinItems([a], !a.pinned),
        },
        "\u{1F4CC}",
      ),
      h("button", { class: "btn icon manage-menu", type: "button", "aria-label": `More actions for ${a.title}`, onclick: () => rowMenu(a) }, "⋯"),
    );
    el.addEventListener("click", (e) => {
      if (!narrow() || e.target.closest("a, button, input")) return;
      toggleOne(a.id);
    });
    return el;
  }

  function groupSection(g) {
    const state_ = selectionState(g.items, selected);
    const box = h("input", {
      type: "checkbox",
      "aria-label": `Select all in ${g.name}`,
      class: "manage-group-check",
      checked: state_ === "all",
      onchange: () => setSelected(toggleAll(g.items, selected)),
    });
    box.indeterminate = state_ === "some";
    const key = g.key || "~other";
    const folded = collapsed.has(key);
    const body = h("div", { class: "manage-rows", role: "rowgroup", hidden: folded }, ...g.items.map(row));
    return h(
      "section",
      { class: "manage-group", "data-group": key },
      h(
        "div",
        { class: "manage-group-head" },
        box,
        h(
          "button",
          {
            class: "manage-group-name",
            type: "button",
            "aria-expanded": String(!folded),
            onclick: () => {
              if (collapsed.has(key)) collapsed.delete(key);
              else collapsed.add(key);
              render();
            },
          },
          g.name,
        ),
        h("span", { class: "artifact-count" }, String(g.items.length)),
        h("span", { class: "muted manage-group-size" }, formatSize(g.size)),
      ),
      body,
    );
  }

  function renderBar() {
    clear(bar);
    const items = selectedItems();
    bar.hidden = items.length === 0;
    document.body.classList.toggle("manage-selecting", items.length > 0);
    if (items.length === 0) return;
    bar.append(
      h("span", { class: "manage-selected" }, `${items.length} selected`),
      h("button", { class: "btn danger small", type: "button", onclick: () => deleteItems(items) }, "Delete"),
      h("button", { class: "btn small", type: "button", onclick: () => pinItems(items, true) }, "Pin"),
      h("button", { class: "btn small", type: "button", onclick: () => pinItems(items, false) }, "Unpin"),
      h("button", { class: "btn small", type: "button", onclick: () => setSelected(new Set()) }, "Clear"),
    );
  }

  function syncToolbar() {
    const projects = manageProjects(data ?? [], ctx.store.fleet?.groups);
    const want = ["", ...projects.map((p) => p.value)];
    const have = [...projectSel.options].map((o) => o.value);
    if (want.join("\u0000") !== have.join("\u0000")) {
      clear(projectSel);
      projectSel.append(h("option", { value: "" }, "All projects"), ...projects.map((p) => h("option", { value: p.value }, p.name)));
    }
    projectSel.value = state.project;
    ageSel.value = String(state.age);
    pinSel.value = state.pinned;
    sortSel.value = state.sort;
    for (const c of chips.children) c.setAttribute("aria-pressed", String(state.kinds.includes(c.dataset.kind)));
    clearLink.hidden = !manageFiltered(state);
  }

  function render() {
    if (disposed || !data) return;
    const focus = document.activeElement;
    const focusId = list.contains(focus) ? focus.closest(".manage-row")?.dataset.id : "";
    const focusKind = list.contains(focus) ? focus.className : "";
    visible = filterArtifactsManage(data, state);
    selected = pruneSelection(selected, visible);
    syncToolbar();
    count.textContent = `${visible.length} of ${data.length}`;
    const st = selectionState(visible, selected);
    selectAll.checked = st === "all";
    selectAll.indeterminate = st === "some";
    clear(list);
    status.hidden = true;
    if (visible.length === 0) {
      list.append(h("div", { class: "empty" }, h("p", {}, data.length === 0 ? "Nothing published yet" : "No artifacts match these filters")));
    } else {
      for (const g of manageGroups(visible, state, ctx.store.fleet?.groups)) list.append(groupSection(g));
    }
    renderBar();
    // The list is rebuilt: put keyboard focus back on the same control of the same row.
    if (focusId && /manage-check|manage-pin|manage-menu/.test(focusKind)) {
      const cls = focusKind.match(/manage-check|manage-pin|manage-menu/)[0];
      list.querySelector(`.manage-row[data-id="${CSS.escape(focusId)}"] .${cls}`)?.focus();
    }
  }

  async function load() {
    try {
      const next = (await get("/v1/artifacts")).artifacts ?? [];
      if (disposed) return;
      data = next;
      render();
    } catch (e) {
      if (disposed || data) return;
      status.textContent = `Could not load artifacts: ${errText(e)}`;
      status.hidden = false;
    }
  }

  let t = null;
  const refresh = () => {
    clearTimeout(t);
    t = setTimeout(load, REFRESH_DEBOUNCE_MS);
  };
  const unsub = ctx.store.subscribe((ev) => {
    if (ev?.type === "artifact") refresh();
    if (ev?.type === "status" && !ctx.store.downSince) refresh();
  });
  const timer = setInterval(() => !document.hidden && load(), POLL_MS);
  load();

  return () => {
    disposed = true;
    clearTimeout(t);
    clearInterval(timer);
    unsub();
    document.body.classList.remove("manage-open", "manage-selecting");
  };
}
