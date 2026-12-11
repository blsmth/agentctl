// Behaviour check of kit.js's before_after block against a stub DOM: the change chip
// maths, tones, null and mixed pairs, header labels, currency and percent. Prints a JSON list of failures ([] when all pass).
// Usage: node blocks9.js <kit.js>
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
  return { main, Kit: window.Kit };
}

const bad = [];
function eq(name, got, want) { if (JSON.stringify(got) !== JSON.stringify(want)) bad.push([name, want, got]); }
const all = (el, pred) => { const out = []; (function walk(e) { e.children.forEach((c) => { if (pred(c)) out.push(c); walk(c); }); })(el); return out; };
const byClass = (el, cls) => all(el, (c) => c.className && c.className.split(" ").includes(cls));
const mk = (blk) => ({ kind: "report", title: "T", date: "2026-12-09", blocks: [].concat(blk, [{ type: "sources", items: [{ label: "log" }] }]) });
// one row -> [before, after, chip text, chip classes]
function row(it, label) {
  const { main } = setup(mk({ type: "before_after", items: [Object.assign({ label: "m" }, it)] }));
  const r = byClass(main, "ba-row")[0];
  const chip = byClass(r, "ba-chip")[0];
  return [byClass(r, "ba-before")[0].textContent, byClass(r, "ba-val")[0].textContent, chip.textContent, chip.className];
}
eq("lower is better and fell", row({ before: 3.12, after: 1.45, better: "lower" }), ["3.12", "1.45", "-1.67 · -54% (good)", "ba-chip good"]);
eq("lower is better and rose", row({ before: 1, after: 2, better: "lower" }), ["1", "2", "+1 · +100% (bad)", "ba-chip bad"]);
eq("higher is better and rose", row({ before: 10, after: 11, better: "higher" }), ["10", "11", "+1 · +10% (good)", "ba-chip good"]);
eq("no better is muted", row({ before: 10, after: 5 }), ["10", "5", "-5 · -50%", "ba-chip "]);
eq("zero change", row({ before: 4, after: 4, better: "lower" }), ["4", "4", "no change", "ba-chip none"]);
eq("before 0 shows the difference only", row({ before: 0, after: 3, better: "lower" }), ["0", "3", "+3 (bad)", "ba-chip bad"]);
eq("negative before uses its magnitude", row({ before: -5, after: -2 }), ["-5", "-2", "+3 · +60%", "ba-chip "]);
eq("small percent keeps a decimal", row({ before: 100, after: 101.5 }), ["100", "101.5", "+1.5 · +1.5%", "ba-chip "]);
eq("string pair has no chip", row({ before: "35 days", after: "7 days" }), ["35 days", "7 days", "", "ba-chip"]);
eq("mixed pair has no chip", row({ before: "n/a", after: 7 }), ["n/a", "7", "", "ba-chip"]);
eq("null before is unknown", row({ before: null, after: 7, better: "lower" }), ["unknown", "7", "", "ba-chip"]);
eq("null after is unknown", row({ before: 7, after: null }), ["7", "unknown", "", "ba-chip"]);
eq("percent is in points", row({ format: "percent", before: 71.5, after: 88, better: "higher" }), ["71.5%", "88%", "+16.5 pp · +23% (good)", "ba-chip good"]);
eq("currency", row({ format: "currency", currency: "USD", before: 1200, after: 900, better: "lower" }), ["$1,200", "$900", "-$300 · -25% (good)", "ba-chip good"]);
eq("duration", row({ format: "duration", before: 90, after: 45, better: "lower" }), ["1m 30s", "45 s", "-45 s · -50% (good)", "ba-chip good"]);

// labels default, custom labels, note, arrow
{
  const { main } = setup(mk({ type: "before_after", items: [{ label: "A", before: 1, after: 2, note: "n" }] }));
  eq("default labels", [byClass(main, "ba-h-before")[0].textContent, byClass(main, "ba-h-after")[0].textContent], ["Before", "After"]);
  eq("note and arrow", [byClass(main, "ba-note")[0].textContent, byClass(main, "ba-arrow")[0].textContent], ["n", "→"]);
  const c = setup(mk({ type: "before_after", before_label: "Baseline", after_label: "Post-fix", items: [{ label: "A", before: 1, after: 2 }] })).main;
  eq("custom labels", [byClass(c, "ba-h-before")[0].textContent, byClass(c, "ba-h-after")[0].textContent], ["Baseline", "Post-fix"]);
}

// validator
{
  const { Kit } = setup(mk({ type: "note", text: "x" }));
  const v = (b) => Kit.validateBlock(b).map((e) => e[0]);
  const it = (o) => ({ type: "before_after", items: [Object.assign({ label: "m", before: 1, after: 2 }, o)] });
  eq("valid", v(it({})), []);
  eq("empty items", v({ type: "before_after", items: [] }), ["items"]);
  eq("missing after", v({ type: "before_after", items: [{ label: "m", before: 1 }] }), ["items[0].after"]);
  eq("null is fine", v(it({ before: null, after: null })), []);
  eq("bool is not", v(it({ before: true })), ["items[0].before"]);
  eq("better", v(it({ better: "smaller" })), ["items[0].better"]);
  eq("label required", v({ type: "before_after", items: [{ before: 1, after: 2 }] }), ["items[0].label"]);
  eq("currency code", v(it({ currency: "dollars" })), ["items[0].currency"]);
}
console.log(JSON.stringify(bad));
