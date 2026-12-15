// Behaviour check of kit.js comparison matrix against a stub DOM: cell rendering for a string, an object and null,
// the recommended tag, the option and row counts, and that a comparison without criteria keeps its cards.
// Prints a JSON list of failures ([] when all pass).
// Usage: node matrix.js <kit.js>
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
const sources = { type: "sources", items: [{ label: "log" }] };
const mk = (blocks) => ({ shape: "comparison", title: "T", blocks: blocks.concat([sources]) });
const bad = [];
function eq(name, got, want) { if (JSON.stringify(got) !== JSON.stringify(want)) bad.push([name, want, got]); }

const all = (el, pred) => { const out = []; walk(el, (e) => { if (pred(e)) out.push(e); }); return out; };
const byClass = (el, cls) => all(el, (e) => e.className.split(" ").includes(cls));
const first = (el, c) => byClass(el, c)[0];
const txt = (el) => (el ? el.textContent : null);
const cmp = (extra) => Object.assign({ type: "comparison", options: [{ name: "A", description: "d", recommended: true }, { name: "B" }, { name: "C" }],
  criteria: [{ label: "Client data", values: [{ lead: "Stays put.", text: "Logs never leave.", tone: "good" }, { lead: "Crosses.", text: "New terms.", tone: "bad" }, "Excerpts **cross**"] },
             { label: "Setup", values: ["2 days", null, { text: "1 day", tone: "warn" }] }] }, extra);

{
  const { main } = setup(mk([cmp()]));
  const mx = first(main, "matrix");
  eq("matrix vars", mx.attrs.style, "--n:3;--rows:3");
  eq("three columns", byClass(main, "mx-opt").length, 3);
  eq("recommended only on A", byClass(main, "mx-opt").map((e) => e.className.split(" ").includes("rec")), [true, false, false]);
  eq("tag", byClass(main, "mx-tag").map(txt), ["Recommended"]);
  eq("labels column", first(main, "mx-labels").children.map(txt), ["", "Client data", "Setup"]);
  const dds = (i) => all(byClass(main, "mx-opt")[i], (e) => e.tag === "dd");
  eq("object cell with lead", txt(dds(0)[0]), "good: + Stays put. Logs never leave.");
  eq("lead class", all(dds(0)[0], (e) => e.tag === "b")[0].className, "good");
  eq("bad cell", txt(dds(1)[0]), "bad: − Crosses. New terms.");
  eq("string cell is inline", txt(dds(2)[0]), "Excerpts cross");
  eq("plain string has no marker", txt(dds(0)[1]), "2 days");
  eq("null is unknown", [txt(dds(1)[1]), dds(1)[1].children[0].className], ["unknown", "unknown"]);
  eq("tone without lead keeps the word", txt(dds(2)[1]), "warning: 1 day");
  eq("every cell has its label", all(byClass(main, "mx-opt")[0], (e) => e.tag === "dt").map(txt), ["Client data", "Setup"]);
  eq("no cards", byClass(main, "options").length, 0);
}
{
  const four = cmp({ options: [{ name: "A" }, { name: "B" }, { name: "C" }, { name: "D" }], criteria: [{ label: "L", values: ["1", "2", "3", "4"] }] });
  eq("four adds a class", first(setup(mk([four])).main, "matrix").className, "matrix n4 four");
}
{
  const { main } = setup(mk([{ type: "comparison", options: [{ name: "A", pros: ["x"] }, { name: "B", cons: ["y"] }] }]));
  eq("without criteria", [byClass(main, "matrix").length, byClass(main, "opt").length], [0, 2]);
}
{
  const { Kit } = setup(mk([cmp()]));
  const v = (b) => Kit.validateBlock(b).map((e) => e[0] + ": " + e[1]);
  eq("valid", v(cmp()), []);
  eq("values count", v(cmp({ criteria: [{ label: "L", values: ["1", "2"] }] })), ["criteria[0].values: 3 options need 3 values, got 2"]);
  eq("five options", v(cmp({ options: [1, 2, 3, 4, 5].map((n) => ({ name: "o" + n })), criteria: [{ label: "L", values: ["1", "2", "3", "4", "5"] }] })).map((x) => x.split(":")[0]), ["options"]);
  eq("pros", v(cmp({ options: [{ name: "A", pros: ["x"] }, { name: "B" }, { name: "C" }] })), ["criteria: use criteria or pros/cons, not both"]);
  eq("bad tone", v(cmp({ criteria: [{ label: "L", values: [{ text: "x", tone: "info" }, "b", "c"] }] })).map((x) => x.split(":")[0]), ["criteria[0].values[0].tone"]);
  eq("empty criteria", v(cmp({ criteria: [] })).map((x) => x.split(":")[0]), ["criteria"]);
  eq("long lead", v(cmp({ criteria: [{ label: "L", values: [{ text: "x", lead: "y".repeat(41) }, "b", "c"] }] })).map((x) => x.split(":")[0]), ["criteria[0].values[0].lead"]);
  eq("label too long", v(cmp({ criteria: [{ label: "y".repeat(41), values: ["a", "b", "c"] }] })).map((x) => x.split(":")[0]), ["criteria[0].label"]);
  eq("number cell", v(cmp({ criteria: [{ label: "L", values: [1, "b", "c"] }] })).map((x) => x.split(":")[0]), ["criteria[0].values[0]"]);
}
console.log(JSON.stringify(bad));
