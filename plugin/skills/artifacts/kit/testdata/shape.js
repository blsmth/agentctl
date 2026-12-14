// Behaviour check of kit.js's page shapes against a tiny stub DOM: the resolver table (shape, the older kind
// and both), and what each shape picks when the author has not: width, contents list, section numbers and
// the sources notice. A spec that declares only kind keeps what that kind always did.
// Prints a JSON list of failures ([] when all pass).
// Usage: node shape.js <kit.js>
"use strict";
const fs = require("fs");
const vm = require("vm");

class El {
  constructor(tag) { this.tag = tag; this.tagName = tag.toUpperCase(); this.children = []; this.listeners = {}; this.attrs = {}; this.className = ""; this._text = ""; this.id = ""; this.open = false; this.scrolled = 0; }
  get textContent() { return this._text + this.children.map((c) => c.textContent).join(""); }
  set textContent(v) { this._text = String(v); this.children = []; }
  append(...kids) { for (const k of kids) { const n = typeof k === "string" ? Object.assign(new El("#text"), { _text: k }) : k; n.parentNode = this; this.children.push(n); } }
  replaceChildren(...kids) { this.children = []; this.append(...kids); }
  get nextSibling() { const c = this.parentNode ? this.parentNode.children : []; return c[c.indexOf(this) + 1] || null; }
  insertBefore(k, ref) { k.parentNode = this; const i = ref ? this.children.indexOf(ref) : -1; if (i < 0) this.children.push(k); else this.children.splice(i, 0, k); return k; }
  prepend(k) { k.parentNode = this; this.children.unshift(k); }
  setAttribute(k, v) { this.attrs[k] = v; }
  removeAttribute(k) { delete this.attrs[k]; }
  hasAttribute(k) { return k in this.attrs; }
  addEventListener(ev, fn) { (this.listeners[ev] = this.listeners[ev] || []).push(fn); }
  scrollIntoView() { this.scrolled++; }
  removeChild(c) { this.children = this.children.filter((x) => x !== c); }
  remove() { if (this.parentNode) this.parentNode.children = this.parentNode.children.filter((c) => c !== this); }
  // enough of querySelector for kit.js: ":scope > h2, :scope > h3" and a descendant by class
  querySelector(sel) {
    if (sel.startsWith(":scope >")) { const tags = sel.split(",").map((x) => x.replace(":scope >", "").trim()); return this.children.find((c) => tags.includes(c.tag)) || null; }
    const cls = sel.replace(".", ""); let f = null; walk(this, (e) => { if (!f && e !== this && e.className.split(" ").includes(cls)) f = e; }); return f;
  }
}
const walk = (el, fn) => { fn(el); el.children.forEach((c) => walk(c, fn)); };

function setup(spec, hash) {
  const main = new El("main");
  const specEl = { textContent: JSON.stringify(spec) };
  const location = { search: "", hash: hash || "" };
  const document = {
    getElementById: (id) => { if (id === "spec") return specEl; if (id === "kit-main") return main; let f = null; walk(main, (e) => { if (e.id === id && !f) f = e; }); return f; },
    querySelector: () => main,
    querySelectorAll: () => [],
    createElement: (t) => new El(t),
    createElementNS: (ns, t) => new El(t),
    createTextNode: (s) => Object.assign(new El("#text"), { _text: s }),
    documentElement: new El("html"), body: new El("body"), head: new El("head"), title: "",
  };
  const window = { document, location, innerHeight: 800, matchMedia: () => ({ matches: false, addEventListener() {}, addListener() {} }), addEventListener() {} };
  const sandbox = { window, document, Intl, Promise, getComputedStyle: () => ({ getPropertyValue: () => "" }) };
  vm.createContext(sandbox);
  vm.runInContext(fs.readFileSync(process.argv[2], "utf8"), sandbox);
  return { main, Kit: window.Kit, location, root: document.documentElement };
}

const bad = [];
function eq(name, got, want) { if (JSON.stringify(got) !== JSON.stringify(want)) bad.push([name, want, got]); }
const all = (el, pred) => { const out = []; walk(el, (e) => { if (pred(e)) out.push(e); }); return out; };
const byClass = (el, cls) => all(el, (e) => e.className.split(" ").includes(cls));

const sec = (title, extra) => Object.assign({ type: "section", title }, extra);
const text = (t, extra) => Object.assign({ type: "text", title: t, text: "x" }, extra);
const sources = { type: "sources", items: [{ label: "log" }] };
const kpis = { type: "kpis", items: [{ label: "A", value: 1 }] };
const four = [sec("One"), sec("Two"), sec("Three"), sec("Four")];

{
  const { Kit } = setup({ shape: "story", title: "T", blocks: [] });
  const table = [
    [{ shape: "briefing" }, "briefing"], [{ shape: "story" }, "story"], [{ shape: "scorecard" }, "scorecard"], [{ shape: "comparison" }, "comparison"],
    [{ shape: "board" }, "board"], [{ shape: "timeline" }, "timeline"], [{ shape: "gallery" }, "gallery"],
    [{ kind: "report" }, "briefing"], [{ kind: "dashboard" }, "board"], [{ kind: "comparison" }, "comparison"], [{ kind: "diagram" }, "gallery"],
    [{ kind: "report", shape: "briefing" }, "briefing"], [{ kind: "dashboard", shape: "board" }, "board"],
    [{ shape: "story", kind: "dashboard" }, "story"], [{ shape: "bogus", kind: "report" }, "briefing"], [{ shape: "bogus" }, ""], [{}, ""], [null, ""],
  ];
  table.forEach(([spec, want]) => eq("resolveShape " + JSON.stringify(spec), Kit.resolveShape(spec), want));
  const errs = (spec) => Kit.validate(Object.assign({ title: "T", blocks: [text("a")] }, spec));
  eq("neither shape nor kind", errs({}), [["shape", "shape is required (or the older kind)"]]);
  eq("shape alone", errs({ shape: "story" }), []);
  eq("kind alone", errs({ kind: "dashboard" }), []);
  eq("matching pair", errs({ shape: "board", kind: "dashboard" }), []);
  eq("mismatch names both", errs({ shape: "story", kind: "dashboard" }), [["shape", 'shape "story" does not match kind "dashboard"; remove kind']]);
  eq("bad shape", errs({ shape: "magazine" }).map((e) => e[0]), ["shape"]);
}

// what a page looks like: [width attribute, contents list, section numbers, main class, notice shown]
function look(spec) {
  const { main, Kit, root } = setup(spec);
  Kit.render();
  return [root.attrs["data-width"] || "", byClass(main, "toc-rail").length > 0, byClass(main, "sec-n").length, main.className.split(" ").includes("dashboard"), byClass(main, "notice").length > 0];
}
const page = (spec, blocks) => Object.assign({ title: "T", blocks: blocks || four.concat([text("a")]) }, spec);

{
  eq("story: prose, no contents, unnumbered", look(page({ shape: "story" })), ["prose", false, 0, false, false]);
  eq("story with a stat block and no sources: notice", look(page({ shape: "story" }, four.concat([kpis]))).slice(4), [true]);
  eq("story with a stat block and sources: no notice", look(page({ shape: "story" }, four.concat([kpis, sources]))).slice(4), [false]);
  eq("scorecard: standard, no contents, unnumbered, notice", look(page({ shape: "scorecard" })), ["", false, 0, false, true]);
  eq("comparison: wide, no contents, numbered, notice", look(page({ shape: "comparison" })), ["wide", false, 4, false, true]);
  eq("board: own width, no contents, numbered, class", look(page({ shape: "board" })), ["", false, 4, true, true]);
  eq("timeline: standard, no contents, unnumbered, no notice without a stat block", look(page({ shape: "timeline" })), ["", false, 0, false, false]);
  eq("gallery: wide, unnumbered, no notice", look(page({ shape: "gallery" })), ["wide", false, 0, false, false]);
  eq("briefing: standard, contents, numbered, notice", look(page({ shape: "briefing" })), ["", true, 4, false, true]);
  // the older kind keeps what it always did
  eq("kind comparison: contents, numbered, no notice, no width", look(page({ kind: "comparison" })), ["", true, 4, false, false]);
  eq("kind diagram: contents, numbered, no notice, no width", look(page({ kind: "diagram" })), ["", true, 4, false, false]);
  eq("kind report: contents, numbered, notice", look(page({ kind: "report" })), ["", true, 4, false, true]);
  eq("kind dashboard: no contents, numbered, class, notice", look(page({ kind: "dashboard" })), ["", false, 4, true, true]);
}

{
  // the author's own settings beat the shape
  eq("explicit width beats shape width", look(page({ shape: "story", theme: { width: "wide" } }))[0], "wide");
  eq("explicit standard width beats shape width", look(page({ shape: "story", theme: { width: "standard" } }))[0], "");
  eq("a style beats shape width", look(page({ shape: "story", theme: { style: "editorial" } }))[0], "");
  eq("a board ignores width", look(page({ shape: "board", theme: { width: "wide" } }))[0], "");
  eq("toc: on beats shape", look(page({ shape: "story", toc: "on" }))[1], true);
  const numbered = page({ shape: "story" }, [sec("One", { numbered: true }), sec("Two"), text("a")]);
  eq("numbered: true beats shape", look(numbered)[2], 1);
  const off = page({ shape: "briefing" }, [sec("One", { numbered: false }), sec("Two"), text("a")]);
  eq("numbered: false beats shape", look(off)[2], 1);
}

process.stdout.write(JSON.stringify(bad));
