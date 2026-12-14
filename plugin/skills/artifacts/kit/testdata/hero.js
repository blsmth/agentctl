// Behaviour check of kit.js's hero block against a stub DOM: the three variants, the value and delta text
// (the same code as a kpi tile), the unit, null, the trend line, size md, and the centred hero under a masthead.
// Prints a JSON list of failures ([] when all pass).
// Usage: node hero.js <kit.js>
"use strict";
const fs = require("fs");
const vm = require("vm");

class El {
  constructor(tag) { this.tag = tag; this.tagName = tag.toUpperCase(); this.children = []; this.listeners = {}; this.attrs = {}; this.className = ""; this._text = ""; this.id = ""; this.open = false; this.scrolled = 0; }
  get classList() { const self = this; return { add(c) { if (!self.className.split(" ").includes(c)) self.className = (self.className + " " + c).trim(); }, contains: (c) => self.className.split(" ").includes(c) }; }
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
  const body = new El("body"), main = new El("main");
  body.append(main);
  const specEl = { textContent: JSON.stringify(spec) };
  const location = { search: "", hash: hash || "" };
  const document = {
    getElementById: (id) => { if (id === "spec") return specEl; if (id === "kit-main") return main; let f = null; walk(main, (e) => { if (e.id === id && !f) f = e; }); return f; },
    querySelector: (sel) => { const m = /^(\w+)\.([\w-]+)$/.exec(sel); return m ? body.children.find((c) => c.tag === m[1] && c.className === m[2]) || null : main; },
    querySelectorAll: () => [],
    createElement: (t) => new El(t),
    createElementNS: (ns, t) => new El(t),
    createTextNode: (s) => Object.assign(new El("#text"), { _text: s }),
    documentElement: new El("html"), body, head: new El("head"), title: "",
  };
  const window = { document, location, innerHeight: 800, matchMedia: () => ({ matches: false, addEventListener() {}, addListener() {} }), addEventListener() {} };
  const sandbox = { window, document, Intl, Promise, getComputedStyle: () => ({ getPropertyValue: () => "" }) };
  vm.createContext(sandbox);
  vm.runInContext(fs.readFileSync(process.argv[2], "utf8"), sandbox);
  return { main, body, Kit: window.Kit, location, root: document.documentElement };
}

const bad = [];
function eq(name, got, want) { if (JSON.stringify(got) !== JSON.stringify(want)) bad.push([name, want, got]); }
const all = (el, pred) => { const out = []; walk(el, (e) => { if (pred(e)) out.push(e); }); return out; };
const byClass = (el, cls) => all(el, (e) => e.className.split(" ").includes(cls));
const cls = (el) => el.className.split(" ")[0];


const hero = (extra) => Object.assign({ type: "hero", variant: "stat", items: [{ value: 312480, format: "currency", currency: "USD" }] }, extra);
const sources = { type: "sources", items: [{ label: "log" }] };
const mk = (blocks, extra) => Object.assign({ shape: "briefing", title: "T", blocks: blocks.concat([sources]) }, extra);
const first = (el, c) => byClass(el, c)[0];
const txt = (el) => (el ? el.textContent : null);

// "$312,480" at lg is a single hero-value; nothing wraps (CSS nowrap) and the text is the kpi's own format
{
  const { main, Kit } = setup(mk([hero({ label: "Revenue", note: "Up **4%**." })]));
  eq("value text", txt(first(main, "hero-value")), "$312,480");
  eq("label", txt(first(main, "hero-label")), "Revenue");
  eq("note", txt(first(main, "hero-note")), "Up 4%.");
  eq("one item has no row", byClass(main, "hero-row").length, 0);
  const kp = setup(mk([{ type: "kpis", items: [{ label: "R", value: 312480, format: "currency", currency: "USD", delta: 4200 }] }]));
  const hp = setup(mk([hero({ items: [{ value: 312480, format: "currency", currency: "USD", delta: 4200 }] })]));
  eq("hero and kpi agree on value", txt(first(hp.main, "hero-value")), txt(first(kp.main, "value")));
  eq("hero and kpi agree on delta", txt(first(hp.main, "hero-delta")), txt(first(kp.main, "delta")));
  eq("delta class", first(hp.main, "hero-delta").className.trim(), "hero-delta");
}
// three stats: a row; unit in a small; null reads "unknown"; tone class and the sr word
{
  const { main } = setup(mk([hero({ items: [
    { label: "High", value: 2, unit: "high", tone: "bad" }, { label: "Medium", value: 4, unit: "medium", tone: "warn" }, { label: "Low", value: null }] })]));
  eq("one row", byClass(main, "hero-row").length, 1);
  eq("three values", byClass(main, "hero-value").length, 3);
  eq("unit", txt(byClass(main, "hero-value")[0]), "2 high (bad)");
  eq("unit element", all(main, (e) => e.tag === "small").length, 2);
  eq("tone class", byClass(main, "hero-value")[0].className, "hero-value tone-bad");
  eq("null is unknown", txt(byClass(main, "hero-value")[2]), "unknown");
  eq("item labels", byClass(main, "hero-label").map(txt), ["High", "Medium", "Low"]);
}
// delta: zero is "no change"; a trend colours it; no delta, no element
{
  const d = (delta, trend) => txt(first(setup(mk([hero({ items: [{ value: 1, delta, trend }] })])).main, "hero-delta"));
  eq("zero", d(0, "bad"), "no change");
  eq("plus", d(0.5, "bad"), "▲ +0.5 (bad)");
  eq("string", d("-3 pts", "good"), "▼ -3 pts (good)");
  eq("none", first(setup(mk([hero()])).main, "hero-delta"), undefined);
}
// a single stat with spark: split layout, a big spark whose dot takes the tone; two points needed
{
  const { main } = setup(mk([hero({ items: [{ value: 0.9, format: "percent", tone: "bad", spark: [0.4, 0.4, 0.4, 0.9] }] })]));
  const h = first(main, "hero");
  eq("split", h.className.split(" ").includes("split"), true);
  eq("grid holds left and spark", [h.children.map(cls), first(h, "hero-grid").children.map(cls)], [["hero-grid"], ["hero-left", "spark-wrap"]]);
  eq("spark class", all(main, (e) => e.tag === "svg")[0].attrs.class, "spark big tone-bad");
  eq("spark range", txt(first(main, "spark-range")), "0.4% to 0.9%");
  const one = setup(mk([hero({ items: [{ value: 1, spark: [5] }] })]));
  eq("one point draws nothing", all(one.main, (e) => e.tag === "svg").length, 0);
  eq("and does not split", first(one.main, "hero").className.split(" ").includes("split"), false);
}
// statement and figure; size md
{
  const st = setup(mk([{ type: "hero", variant: "statement", label: "Recommendation", text: "Run it in **their** account." }])).main;
  eq("statement", txt(first(st, "hero-statement")), "Run it in their account.");
  eq("statement tag", first(st, "hero-statement").tag, "p");
  const fg = setup(mk([{ type: "hero", variant: "figure", src: "https://example.com/a.png", alt: "A map", caption: "Sites" }])).main;
  eq("figure", [first(fg, "hero-figure").children.map((c) => c.tag), txt(first(fg, "hero-figure").children[1])], [["img", "figcaption"], "Sites"]);
  eq("size md", first(setup(mk([hero({ size: "md" })])).main, "hero").className.split(" ").includes("hero-md"), true);
}
// under a masthead a hero straight after the header is centred; later ones, and other headers, are not
{
  const c = (blocks, theme) => byClass(setup(mk(blocks, { theme })).main, "hero").map((h) => h.className.split(" ").includes("center"));
  eq("masthead first", c([hero(), hero()], { header: "masthead" }), [true, false]);
  eq("masthead after text", c([{ type: "text", text: "x" }, hero()], { header: "masthead" }), [false]);
  eq("standard", c([hero()], { header: "standard" }), [false]);
  eq("editorial default", c([hero()], { style: "editorial" }), [true]);
}
// validation mirrors the Go validator
{
  const v = (b) => setupV.Kit.validateBlock(b).map((e) => e[0]);
  var setupV = setup(mk([hero()]));
  eq("no variant", v({ type: "hero", text: "x" }), ["variant"]);
  eq("four items", v(hero({ items: [{ value: 1 }, { value: 2 }, { value: 3 }, { value: 4 }].map((x, i) => Object.assign(x, { label: "l" + i })) })), ["items"]);
  eq("statement with items", v({ type: "hero", variant: "statement", text: "x", items: [{ value: 1 }] }), ["items"]);
  eq("spark on two", v(hero({ items: [{ label: "a", value: 1, spark: [1, 2] }, { label: "b", value: 2 }] })), ["items[0].spark"]);
  eq("label needed with two", v(hero({ items: [{ label: "a", value: 1 }, { value: 2 }] })), ["items[1].label"]);
  eq("no alt", v({ type: "hero", variant: "figure", src: "https://example.com/a.png" }), ["alt"]);
  eq("collapsed", v({ type: "hero", variant: "statement", text: "x", collapsed: true }), ["collapsed"]);
  eq("title", v({ type: "hero", variant: "statement", text: "x", title: "t" }), ["title"]);
  eq("unit too long", v(hero({ items: [{ value: 1, unit: "x".repeat(13) }] })), ["items[0].unit"]);
  eq("span and break_before ok", v(hero({ span: "half", break_before: false })), []);
  eq("note on statement", v({ type: "hero", variant: "statement", text: "x", note: "n" }), ["note"]);
}
console.log(JSON.stringify(bad));
