// Behaviour check of kit.js's K10 chart additions against a stub DOM: the HTML
// "bars" chart (widths, formats, null, zero max), the doughnut HTML legend and
// the validation rules. Prints a JSON list of failures ([] when all pass).
// Usage: node bars10.js <kit.js>
"use strict";
const fs = require("fs");
const vm = require("vm");

class El {
  constructor(tag) { this.tag = tag; this.children = []; this.listeners = {}; this.attrs = {}; this.style = {}; this.className = ""; this._text = ""; }
  get textContent() { return this._text + this.children.map((c) => c.textContent).join(""); }
  set textContent(v) { this._text = String(v); this.children = []; }
  append(...kids) { for (const k of kids) { const n = typeof k === "string" ? Object.assign(new El("#text"), { _text: k }) : k; n.parent = this; this.children.push(n); } }
  replaceChildren(...kids) { this.children = []; this.append(...kids); }
  remove() { if (this.parent) this.parent.children.splice(this.parent.children.indexOf(this), 1); }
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
  return { main, Kit: window.Kit };
}

const bad = [];
function eq(name, got, want) { if (JSON.stringify(got) !== JSON.stringify(want)) bad.push([name, want, got]); }
const all = (el, pred) => { const out = []; (function walk(e) { e.children.forEach((c) => { if (pred(c)) out.push(c); walk(c); }); })(el); return out; };
const byClass = (el, cls) => all(el, (c) => c.className && c.className.split(" ").includes(cls));
const byTag = (el, tag) => all(el, (c) => c.tag === tag);
const mk = (blk) => ({ kind: "report", title: "T", date: "2026-12-09", blocks: [].concat(blk, [{ type: "sources", items: [{ label: "log" }] }]) });
const kids = (el) => el.children.map((c) => c.tag + ":" + c.textContent);

const chart = (extra) => mk(Object.assign({ type: "chart", chart: "bars", labels: ["A", "B", "C"], series: [{ name: "s", values: [30, 3, null] }] }, extra));
const rows = (main) => byClass(main, "bar-row");
const part = (row, cls) => byClass(row, cls)[0];

// bars: width is value / max, null is unknown with no fill, values are formatted
{
  const { main } = setup(chart({ format: "currency", currency: "USD", unit: "per 1M" }));
  const r = rows(main);
  eq("row count", r.length, 3);
  eq("widths", r.map((x) => part(x, "fill").style.width), ["100%", "10%", "0"]);
  eq("values", r.map((x) => part(x, "num").textContent), ["$30 per 1M", "$3 per 1M", "unknown"]);
  eq("null row class", r.map((x) => x.className), ["bar-row", "bar-row", "bar-row none"]);
  eq("no canvas", byTag(main, "canvas").length, 0);
}
{
  const r = rows(setup(chart({ series: [{ name: "s", values: [0, 0, 0] }] })).main);
  eq("max 0 gives zero-width fills", r.map((x) => part(x, "fill").style.width), ["0", "0", "0"]);
  eq("all null", rows(setup(chart({ series: [{ name: "s", values: [null, null, null] }] })).main).map((x) => part(x, "num").textContent), ["unknown", "unknown", "unknown"]);
  eq("all equal", rows(setup(chart({ series: [{ name: "s", values: [5, 5, 5] }] })).main).map((x) => part(x, "fill").style.width), ["100%", "100%", "100%"]);
  eq("single bar", rows(setup(chart({ labels: ["A"], series: [{ name: "s", values: [7] }] })).main).map((x) => part(x, "fill").style.width), ["100%"]);
  eq("percent takes 0.9 for 0.9%", rows(setup(chart({ format: "percent", labels: ["A"], series: [{ name: "s", values: [0.9] }] })).main).map((x) => part(x, "num").textContent), ["0.9%"]);
}

// doughnut: an HTML legend with value and share, a zero slice reads 0%
{
  const { main } = setup(mk({ type: "chart", chart: "doughnut", unit: "runs", labels: ["Pass", "Fail", "Skip"], series: [{ name: "s", values: [3, 0, 1] }] }));
  const li = byTag(byClass(main, "dough-legend")[0], "li");
  eq("legend rows", li.map((x) => x.textContent), ["Pass3 runs · 75.0%", "Fail0 runs · 0.0%", "Skip1 runs · 25.0%"]);
}

// validation
{
  const { Kit } = setup(chart());
  const v = (b) => Kit.validateBlock(Object.assign({ type: "chart", chart: "bars", labels: ["a", "b"], series: [{ name: "s", values: [1, 2] }] }, b)).map((e) => e[0]);
  eq("valid bars", v({}), []);
  eq("two series", v({ series: [{ name: "a", values: [1, 2] }, { name: "b", values: [1, 2] }] }), ["series"]);
  eq("negative", v({ series: [{ name: "s", values: [1, -2] }] }), ["series[0].values[1]"]);
  eq("horizontal etc.", v({ horizontal: true, x_axis: "date", x_label: "x", y_label: "y" }), ["horizontal", "x_axis", "x_label", "y_label"]);
  eq("labels required", v({ labels: undefined }), ["labels", "series[0].values"]);
  eq("format on a line", v({ chart: "line", format: "number" }), ["format"]);
  eq("currency on a bar", v({ chart: "bar", currency: "USD" }), ["currency"]);
  eq("values on bars", v({ values: true }), ["values"]);
  eq("values on a line", v({ chart: "line", values: true }), ["values"]);
  eq("values on a bar", v({ chart: "bar", values: true }), []);
  eq("values not bool", v({ chart: "bar", values: "yes" }), ["values"]);
}
console.log(JSON.stringify(bad));
