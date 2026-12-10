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
  append(...kids) { for (const k of kids) this.children.push(typeof k === "string" ? Object.assign(new El("#text"), { _text: k }) : k); }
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
  const swapped = Object.assign({}, example, { kind: "report" });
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

process.stdout.write(JSON.stringify(bad));
