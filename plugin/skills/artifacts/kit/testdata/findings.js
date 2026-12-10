// Behaviour check of kit.js's findings block against a stub DOM: severity
// sort (stable), chip counts and tones, the limit button, dimming of fixed
// items. Prints a JSON list of failures ([] when all pass).
// Usage: node findings.js <kit.js>
"use strict";
const fs = require("fs");
const vm = require("vm");

class El {
  constructor(tag) { this.tag = tag; this.children = []; this.listeners = {}; this.attrs = {}; this.className = ""; this._text = ""; }
  get textContent() { return this._text + this.children.map((c) => c.textContent).join(""); }
  set textContent(v) { this._text = String(v); this.children = []; }
  append(...kids) { for (const k of kids) { const n = typeof k === "string" ? Object.assign(new El("#text"), { _text: k }) : k; n.parent = this; this.children.push(n); } }
  replaceChildren(...kids) { this.children = []; this.append(...kids); }
  prepend(k) { this.children.unshift(k); }
  insertBefore(k, ref) { const i = ref ? this.children.indexOf(ref) : -1; if (i < 0) this.children.push(k); else this.children.splice(i, 0, k); }
  get nextSibling() { const sib = this.parent ? this.parent.children : []; return sib[sib.indexOf(this) + 1] || null; }
  setAttribute(k, v) { this.attrs[k] = v; }
  getAttribute(k) { return this.attrs[k]; }
  removeAttribute(k) { delete this.attrs[k]; }
  hasAttribute(k) { return k in this.attrs; }
  addEventListener(t, f) { (this.listeners[t] = this.listeners[t] || []).push(f); }
}

function setup(spec) {
  const main = new El("main");
  const html = new El("html");
  const document = {
    getElementById: (id) => (id === "spec" ? { textContent: JSON.stringify(spec) } : id === "kit-main" ? main : null),
    querySelector: () => main,
    querySelectorAll: () => [],
    createElement: (t) => new El(t),
    createElementNS: (ns, t) => new El(t),
    createTextNode: (s) => Object.assign(new El("#text"), { _text: s }),
    documentElement: html,
    body: new El("body"),
    head: new El("head"),
    title: "",
  };
  const window = { document, matchMedia: () => ({ matches: false, addEventListener() {}, addListener() {} }), location: { search: "" }, addEventListener() {} };
  window.parent = window;
  const sandbox = { window, document, Intl, Promise, getComputedStyle: () => ({ getPropertyValue: () => "" }) };
  vm.createContext(sandbox);
  vm.runInContext(fs.readFileSync(process.argv[2], "utf8"), sandbox);
  return { main };
}

const bad = [];
function eq(name, got, want) { if (JSON.stringify(got) !== JSON.stringify(want)) bad.push([name, want, got]); }
const all = (el, pred) => { const out = []; (function walk(e) { e.children.forEach((c) => { if (pred(c)) out.push(c); walk(c); }); })(el); return out; };
const byClass = (el, cls) => all(el, (c) => c.className && c.className.split(" ").includes(cls));

const it = (title, severity, extra) => Object.assign({ title, severity }, extra);
const items = [it("a-low", "low"), it("b-crit", "critical"), it("c-high", "high"), it("d-info", "info"), it("e-crit", "critical", { status: "Fixed" }), it("f-med", "medium"), it("g-high", "high")];
const mk = (blk) => ({ kind: "report", title: "T", date: "2026-12-09", blocks: [Object.assign({ type: "findings" }, blk), { type: "sources", items: [{ label: "log" }] }] });

{
  const { main } = setup(mk({ items }));
  const rows = byClass(main, "finding");
  eq("sort order", rows.map((r) => byClass(r, "finding-title")[0].textContent), ["b-crit", "e-crit", "c-high", "g-high", "f-med", "a-low", "d-info"]);
  eq("severity words", rows.map((r) => byClass(r, "finding-sev")[0].textContent), ["Critical", "Critical", "High", "High", "Medium", "Low", "Info"]);
  eq("chips", byClass(main, "sev-chip").map((c) => [c.textContent, c.className]), [["1 critical", "sev-chip bad"], ["2 high", "sev-chip bad"], ["1 medium", "sev-chip warn"], ["1 low", "sev-chip "], ["1 info", "sev-chip "], ["1 resolved", "sev-chip"]]);
  eq("dim", rows.map((r) => r.className.includes("resolved")), [false, true, false, false, false, false, false]);
  eq("no button", byClass(main, "finding-more").length, 0);
}
{
  const { main } = setup(mk({ items: [it("done-first", "high", { status: "fixed" }), it("open-later", "high"), it("done2", "medium", { status: "accepted" })] }));
  eq("open before resolved", byClass(main, "finding-title").map((t) => t.textContent), ["open-later", "done-first", "done2"]);
  eq("chips count open only", byClass(main, "sev-chip").map((c) => c.textContent), ["1 high", "2 resolved"]);
}
{
  const { main } = setup(mk({ items: [it("only", "high")] }));
  eq("single chips", byClass(main, "sev-chip").map((c) => c.textContent), ["1 high"]);
}
{
  const { main } = setup(mk({ items, limit: 3 }));
  const rows = byClass(main, "finding"), btn = byClass(main, "finding-more")[0];
  eq("limit hides", rows.map((r) => !!r.hidden), [false, false, false, true, true, true, true]);
  eq("limit button", btn.textContent, "Show 4 more findings");
  btn.listeners.click[0]();
  eq("expanded", rows.map((r) => !!r.hidden), [false, false, false, false, false, false, false]);
  eq("expanded label", btn.textContent, "Show fewer findings");
  btn.listeners.click[0]();
  eq("collapsed again", rows.filter((r) => r.hidden).length, 4);
}
{
  const { main } = setup(mk({ items, limit: 7 }));
  eq("limit == count: no button", byClass(main, "finding-more").length, 0);
  const one = setup(mk({ items, limit: 6 }));
  eq("one more", byClass(one.main, "finding-more")[0].textContent, "Show 1 more finding");
}
{
  const st = (v) => it("s", "low", { status: v });
  const { main } = setup(mk({ items: [st("open"), st("In Progress"), st("fixed"), st("whatever")] }));
  eq("finding status badges", byClass(main, "badge").map((b) => b.className), ["badge warn", "badge warn", "badge ", "badge good"]);
}
{
  const spec = { kind: "report", title: "T", date: "2026-12-09", blocks: [
    { type: "table", columns: [{ key: "n", label: "N" }, { key: "s", label: "S", type: "status" }], rows: [{ n: "a", s: "In Progress" }, { n: "b", s: "open" }] },
    { type: "sources", items: [{ label: "log" }] }] };
  const { main } = setup(spec);
  eq("table status stays neutral", byClass(main, "badge").map((b) => b.className.trim()).filter((c, i, a) => a.length > 0).slice(0, 2), ["badge", "badge"]);
}
console.log(JSON.stringify(bad));
