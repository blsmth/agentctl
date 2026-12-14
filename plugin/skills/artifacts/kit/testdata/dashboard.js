// Behaviour check of kit.js's dashboard pieces against a tiny stub DOM: the
// dashboard example renders with no error cards, swapping its kind for report
// changes nothing but the class on main, tabs switch panels (and keep every
// panel in the DOM for print), counts follow table filters, kpi tones colour
// the value and an empty list shows its empty text.
// Prints a JSON list of failures ([] when all pass).
// Usage: node dashboard.js <kit.js> <examples/dashboard.json>
"use strict";
const fs = require("fs");
const vm = require("vm");

class El {
  constructor(tag) { this.tag = tag; this.children = []; this.listeners = {}; this.attrs = {}; this.className = ""; this._text = ""; this.value = ""; this.checked = false; }
  get textContent() { return this._text + this.children.map((c) => c.textContent).join(""); }
  set textContent(v) { this._text = String(v); this.children = []; }
  append(...kids) { for (const k of kids) { const n = typeof k === "string" ? Object.assign(new El("#text"), { _text: k }) : k; n.parentNode = this; this.children.push(n); } }
  get nextSibling() { const c = this.parentNode ? this.parentNode.children : []; return c[c.indexOf(this) + 1] || null; }
  insertBefore(k, ref) { k.parentNode = this; const i = ref ? this.children.indexOf(ref) : -1; if (i < 0) this.children.push(k); else this.children.splice(i, 0, k); return k; }
  appendChild(k) { this.append(k); return k; }
  removeChild(k) { this.children = this.children.filter((c) => c !== k); }
  replaceChildren(...kids) { this.children = []; this.append(...kids); }
  prepend(k) { this.children.unshift(k); }
  setAttribute(k, v) { this.attrs[k] = v; }
  removeAttribute(k) { delete this.attrs[k]; }
  hasAttribute(k) { return k in this.attrs; }
  addEventListener(t, f) { (this.listeners[t] = this.listeners[t] || []).push(f); }
  fire(t, ev) { (this.listeners[t] || []).forEach((f) => f(ev)); }
  all(tag) { return this.children.flatMap((c) => (c.tag === tag ? [c] : []).concat(c.all ? c.all(tag) : [])); }
}

function setup(spec, print) {
  const main = new El("main");
  const document = {
    getElementById: (id) => (id === "spec" ? { textContent: JSON.stringify(spec) } : id === "kit-main" ? main : null),
    querySelector: () => main,
    createElement: (t) => new El(t),
    createElementNS: (ns, t) => new El(t),
    createTextNode: (s) => Object.assign(new El("#text"), { _text: s }),
    documentElement: new El("html"),
    body: new El("body"),
    head: new El("head"),
    title: "",
  };
  const window = { document, matchMedia: (q) => ({ matches: q === "print" ? print.on : false, addEventListener() {}, addListener() {} }), location: { search: "" }, addEventListener() {} };
  const sandbox = { window, document, Intl, Promise, getComputedStyle: () => ({ getPropertyValue: () => "" }) };
  vm.createContext(sandbox);
  vm.runInContext(fs.readFileSync(process.argv[2], "utf8"), sandbox);
  return { main, Kit: window.Kit, window };
}


const example = JSON.parse(fs.readFileSync(process.argv[3], "utf8"));
const bad = [];
function eq(name, got, want) { if (JSON.stringify(got) !== JSON.stringify(want)) bad.push([name, want, got]); }
const byClass = (el, cls) => { const out = []; (function walk(e) { e.children.forEach((c) => { if (c.className && c.className.split(" ").includes(cls)) out.push(c); walk(c); }); })(el); return out; };

{
  const { main, Kit } = setup(example, { on: false });
  Kit.render();
  eq("dashboard renders no error cards", byClass(main, "error-card").length, 0);
  eq("dashboard class on main", main.className, "dashboard");
  eq("example validates", Kit.validate(example), []);
  const tabs = main.all("button").filter((b) => b.className === "tab");
  eq("two tabs", tabs.map((b) => b.textContent), ["Merge requests (4 of 5)", "Issues (4)"]);
  eq("first tab active", tabs.map((b) => b.attrs["aria-selected"]), ["true", "false"]);
  const panels = byClass(main, "tabpanel");
  eq("panels hidden", panels.map((p) => !!p.hidden), [false, true]);
  eq("print labels present for every panel", byClass(main, "tab-label").map((h) => h.textContent), ["Merge requests", "Issues"]);
  tabs[1].fire("click");
  eq("tab click swaps panels", [panels.map((p) => !!p.hidden), tabs.map((b) => b.attrs["aria-selected"])], [[true, false], ["false", "true"]]);
  tabs[1].fire("keydown", { key: "ArrowLeft" });
  eq("arrow key moves to the previous tab", panels.map((p) => !!p.hidden), [false, true]);
  const counts = byClass(main, "count").map((c) => c.textContent);
  eq("counts", counts, ["(3)", "(4)", "(5)", "(5)", "(4 of 5)", "(4)", "(2)"]);
  const kv = byClass(main, "value").map((v) => v.className);
  eq("kpi value tones", kv, ["value tone-info", "value tone-warn", "value tone-bad", "value tone-warn", "value tone-good"]);
  // the MR table count follows its controls: stale-only toggle
  const mrPanel = panels[0];
  const box = mrPanel.all("div").find((d) => d.className === "table-block");
  const toggles = box.all("input").filter((i) => i.type === "checkbox");
  eq("tab button carries the count", tabs.map((b) => b.textContent), ["Merge requests (4 of 5)", "Issues (4)"]);
  eq("tab titled like its label drops the block h2", mrPanel.all("h2").map((h) => h.className), ["tab-label"]);
  const cnt = byClass(tabs[0], "count")[0];
  eq("draft toggle default hides the draft", cnt.textContent, "(4 of 5)");
  toggles[0].checked = true; toggles[0].fire("change");
  eq("count includes drafts", cnt.textContent, "(5)");
  toggles[1].checked = true; toggles[1].fire("change");
  eq("count follows stale-only", cnt.textContent, "(2 of 5)");
  eq("tab button text follows", tabs[0].textContent, "Merge requests (2 of 5)");
}

{
  const t = (title) => ({ type: "table", title, tab: title === "Other title" ? "A" : "B", count: true, columns: [{ key: "a", label: "A" }], rows: [{ a: "x" }] });
  const { main, Kit } = setup({ kind: "comparison", title: "T", blocks: [t("Other title"), t("B")] }, { on: false });
  Kit.render();
  const panels = byClass(main, "tabpanel");
  eq("kept h2 in panel A", panels[0].all("h2").map((h) => h.className), ["tab-label", ""]);
  eq("dropped h2 in panel B", panels[1].all("h2").map((h) => h.className), ["tab-label"]);
}

{
  // a broken block titled like its tab keeps its error heading
  const { main, Kit } = setup({ kind: "comparison", title: "T", blocks: [{ type: "table", title: "MRs", tab: "MRs", columns: [] }, { type: "text", tab: "B", text: "x" }] }, { on: false });
  Kit.render();
  const card = byClass(main, "error-card")[0];
  eq("error card keeps its heading in a same-titled tab", card && card.children[0].textContent.indexOf("Block 0") === 0, true);
}

{
  const swapped = Object.assign({}, example, { shape: "briefing" });
  const { main, Kit } = setup(swapped, { on: false });
  Kit.render();
  eq("report kind validates", Kit.validate(swapped), []);
  eq("report renders no error cards", byClass(main, "error-card").length, 0);
  eq("report has no dashboard class", main.className, "");
  const a = setup(example, { on: false }), b = setup(swapped, { on: false });
  a.Kit.render(); b.Kit.render();
  const shape = (e) => (e.tag || "") + "." + (e.className || "") + "[" + (e.children || []).map(shape).join(",") + "]";
  const strip = (m) => m.children.map(shape).join("|");
  eq("kind changes no DOM structure (page-head and blocks)", strip(a.main), strip(b.main));
}

{
  const { main, Kit } = setup({ kind: "comparison", title: "T", blocks: [
    { type: "list", title: "Empty", count: true, items: [] },
    { type: "list", items: [], empty: "All clear." },
    { type: "list", items: [{ text: "a **b**", note: "n", tone: "bad" }, { text: "c" }] },
  ] }, { on: false });
  Kit.render();
  eq("empty list default text", main.all("p").filter((p) => /list-empty/.test(p.className)).map((p) => p.textContent), ["Nothing here.", "All clear."]);
  eq("empty list count", byClass(main, "count").map((c) => c.textContent), ["(0)"]);
  eq("list tone class", main.all("li").map((l) => l.className), ["tone-bad", ""]);
}

{
  const { Kit } = setup({ kind: "comparison", title: "T", blocks: [] }, { on: false });
  const run = (blocks) => Kit.validate({ kind: "comparison", title: "T", blocks }).map((e) => e[0]);
  const t = (tab, extra) => Object.assign({ type: "text", text: "x", tab }, extra || {});
  eq("one label in a run", run([t("A"), t("A")]), ["blocks[0].tab"]);
  eq("two labels ok", run([t("A"), t("B"), t("A")]), []);
  eq("runs are split by an untabbed block", run([t("A"), t("B"), { type: "text", text: "x" }, t("C")]), ["blocks[3].tab"]);
  eq("tab + collapsed", Kit.validateBlock(t("A", { collapsed: true, title: "x" })).map((e) => e[0]), ["tab"]);
  eq("tab + half", Kit.validateBlock(t("A", { span: "half" })).map((e) => e[0]), ["tab"]);
  eq("count needs a title", Kit.validateBlock({ type: "list", count: true, items: [] }).map((e) => e[0]), ["count"]);
}


// compare display: no-change delta, row marks, the changed-only toggle, the note (K8)
{
  const cols = [{ key: "id", label: "Id", type: "link" }, { key: "st", label: "St" }];
  const rows = [1, 2, 3, 4].map((n) => ({ id: { text: "#" + n, url: "https://example.com/" + n }, st: "ok" }));
  const table = { type: "table", title: "Builds", row_key: "id", columns: cols, rows, totals: [] };
  const spec = (blocks, tables, extra) => ({ kind: "dashboard", title: "T", date: "2026-12-10T08:00:00Z", blocks, _meta: Object.assign({ rev: 2, published: "2026-12-10T08:01:00Z", compare: { rev: 1, date: "2026-12-09T08:00:00Z" }, tables }, extra) });
  const run = (sp, print) => { const s = setup(sp, { on: !!print }); s.Kit.render(); return s; };
  const marks = (m) => byClass(m, "mark").map((e) => e.className);

  // zero delta
  {
    const { main } = run(spec([{ type: "kpis", items: [{ label: "A", value: 3, delta: 0, trend: "good" }, { label: "B", value: 3, delta: 2, trend: "good" }] }], {}));
    eq("zero delta reads no change", byClass(main, "delta").map((d) => d.textContent), ["no change", "▲ +2 (good)"]);
    eq("zero delta has no trend class", byClass(main, "delta")[0].className.trim(), "delta none");
  }
  // table directly, then inside a section with a hoisted decisions block (spec index 4 is not the DOM position)
  {
    const sp = spec([{ type: "section", title: "S" }, { type: "decisions", items: [{ text: "Q?", options: ["Y", "N"] }] }, { type: "text", text: "x" }, { type: "text", text: "y" }, table],
      { 4: { new: ["#4"], changed: ["#2", "#nope"], gone: 2 }, 0: { new: ["#1"], changed: [], gone: 0 }, 99: { new: ["#1"], changed: [], gone: 0 } });
    const { main } = run(sp);
    eq("marks on new and changed rows only", marks(main), ["mark changed", "mark new"]);
    eq("marked rows carry words", byClass(main, "sr").map((e) => e.textContent).filter((t) => /^(new|changed) $/.test(t)), ["changed ", "new "]);
    eq("note", byClass(main, "compare-note").map((e) => e.textContent), ["● 1 new, ○ 1 changed, 2 gone since Dec 9, 2026"]);
    const box = byClass(main, "table-block")[0];
    const cb = box.all("input").filter((i) => i.type === "checkbox");
    eq("toggle present, off", cb.map((c) => c.checked), [false]);
    eq("toggle label", byClass(box, "ctl").map((l) => l.textContent), ["New or changed only"]);
    cb[0].checked = true; cb[0].fire("change");
    eq("toggle keeps marked rows", box.all("tbody")[0].all("tr").length, 2);
  }
  // an index that is not a table, out of range, or with no row_key: no marks, no note, no toggle
  {
    const { main } = run(spec([{ type: "text", text: "x" }, table], { 0: { new: ["#1"], changed: [], gone: 1 }, 7: { new: ["#1"], changed: [], gone: 1 } }));
    eq("stale indexes mark nothing", [marks(main), byClass(main, "compare-note").length, main.all("input").length], [[], 0, 0]);
    const nokey = Object.assign({}, table); delete nokey.row_key;
    const r = run(spec([nokey], { 0: { new: ["#1"], changed: [], gone: 0 } }));
    eq("no row_key: nothing", [marks(r.main), byClass(r.main, "compare-note").length], [[], 0]);
    const noMeta = run({ kind: "dashboard", title: "T", blocks: [table] });
    eq("no _meta: nothing", [marks(noMeta.main), byClass(noMeta.main, "compare-note").length, noMeta.main.all("input").length], [[], 0, 0]);
  }
  // nothing new or changed: a note, no toggle; keys that match no row: toggle but no marks
  {
    const { main } = run(spec([table], { 0: { new: [], changed: [], gone: 0 } }));
    eq("quiet table", [byClass(main, "compare-note").map((e) => e.textContent), main.all("input").length], [["No changes since Dec 9, 2026"], 0]);
    const g = run(spec([table], { 0: { new: [], changed: [], gone: 3 } }));
    eq("gone only", byClass(g.main, "compare-note").map((e) => e.textContent), ["3 gone since Dec 9, 2026"]);
  }
  // the cap applies after the toggle; totals are never marked; print keeps marks and note
  {
    const many = Array.from({ length: 30 }, (_, i) => ({ id: "r" + i, v: i }));
    const t = { type: "table", row_key: "id", columns: [{ key: "id", label: "Id" }, { key: "v", label: "V", type: "number" }], rows: many, totals: ["v"] };
    const { main } = run(spec([t], { 0: { new: ["r25", "r26", "r27"], changed: ["r3"], gone: 0 } }));
    const box = byClass(main, "table-block")[0], body = () => box.all("tbody")[0].all("tr").length;
    eq("capped before the toggle", body(), 20);
    const cb = box.all("input").filter((i) => i.type === "checkbox")[0];
    cb.checked = true; cb.fire("change");
    eq("toggle first, then cap", body(), 4);
    eq("show all hidden when under the cap", byClass(box, "show-all")[0].hidden, true);
    eq("totals row unmarked", box.all("tfoot")[0].all("span").filter((e) => /mark/.test(e.className)).length, 0);
    const p = run(spec([t], { 0: { new: ["r25"], changed: [], gone: 0 } }), true);
    eq("print keeps note and marks", [byClass(p.main, "compare-note").length, marks(p.main)], [1, ["mark new"]]);
  }
  // the shared key fixture: Go's keyOf (compare.go) is held to the same table
  {
    const cases = JSON.parse(fs.readFileSync(process.argv[4] || __dirname + "/rowkeys.json", "utf8"));
    const { Kit } = setup({ kind: "dashboard", title: "T", blocks: [] }, { on: false });
    cases.forEach((c) => eq("rowKey: " + c.name, Kit.rowKey(c.cell), c.key));
  }
}

// printing: a chart built in a hidden tab panel would be 0x0 and print as an empty box, so with the print
// media type no panel is hidden, and clicking a tab keeps them all shown
{
  const { main, Kit } = setup(example, { on: true });
  Kit.render();
  const panels = byClass(main, "tabpanel");
  eq("print: no tab panel hidden", panels.map((p) => !!p.hidden), [false, false]);
  const tabs = main.all("button").filter((b) => b.className === "tab");
  tabs[1].fire("click");
  eq("print: still none hidden after a click", panels.map((p) => !!p.hidden), [false, false]);
}

process.stdout.write(JSON.stringify(bad));
