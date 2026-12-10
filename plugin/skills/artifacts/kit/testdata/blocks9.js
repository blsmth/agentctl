// Behaviour check of kit.js's K9 blocks against a stub DOM: ordered lists and
// sub-headings in text, list limit and group, note, risks sort, checklist
// "decided". Prints a JSON list of failures ([] when all pass).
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
const byTag = (el, tag) => all(el, (c) => c.tag === tag);
const mk = (blk) => ({ kind: "report", title: "T", date: "2026-12-09", blocks: [].concat(blk, [{ type: "sources", items: [{ label: "log" }] }]) });
const kids = (el) => el.children.map((c) => c.tag + ":" + c.textContent);

// text: ordered lists restart, digits are ignored, ### is an h4, a year is not a list
{
  const text = "### Before **now**\n1. one\n2) two\n\n### After\n7. restart\n\n1. first\n\n2026. was a year\n\n- bullet\n1. ordered\n###nope";
  const { main } = setup(mk({ type: "text", text }));
  const box = byClass(main, "text")[0];
  eq("text structure", box.children.map((c) => c.tag), ["h4", "ol", "h4", "ol", "ol", "p", "ul", "ol", "p"]);
  eq("h4 content", [box.children[0].textContent, box.children[0].children.map((c) => c.tag)], ["Before now", ["#text", "strong"]]);
  eq("ol items", kids(box.children[1]), ["li:one", "li:two"]);
  eq("a blank line starts a second list", [kids(box.children[3]), kids(box.children[4])], [["li:restart"], ["li:first"]]);
  eq("year stays a paragraph", box.children[5].textContent, "2026. was a year");
  eq("bullet then ordered are two lists", [kids(box.children[6]), kids(box.children[7])], [["li:bullet"], ["li:ordered"]]);
  eq("### without a space is text", box.children[8].textContent, "###nope");
}

// list: limit, group, count stays the total
{
  const items = [{ text: "a1", group: "A" }, { text: "a2", group: "A" }, { text: "b1", group: "B" }, { text: "a3", group: "A" }, { text: "x" }];
  const { main } = setup(mk({ type: "list", title: "L", count: true, limit: 3, items }));
  const heads = byClass(main, "list-group"), lis = byTag(byClass(main, "block-list")[0], "li"), btn = byClass(main, "list-more")[0];
  eq("group headings, runs not merged", heads.map((h) => h.textContent), ["A", "B", "A"]);
  eq("limit cap on the flat order", lis.map((l) => !!l.hidden), [false, false, false, true, true]);
  eq("heading of a fully hidden run is hidden", heads.map((h) => !!h.hidden), [false, false, true]);
  eq("count is the total", byClass(main, "count")[0].textContent, "(5)");
  eq("button", [btn.textContent, btn.tag, btn.attrs["aria-expanded"]], ["Show 2 more", "button", "false"]);
  btn.listeners.click[0]();
  eq("expanded", [lis.filter((l) => l.hidden).length, heads.filter((h) => h.hidden).length, btn.textContent, btn.attrs["aria-expanded"]], [0, 0, "Show fewer", "true"]);
  btn.listeners.click[0]();
  eq("collapsed again", [lis.filter((l) => l.hidden).length, heads.filter((h) => h.hidden).length], [2, 1]);
  for (const limit of [5, 9]) eq("no button when limit >= count (" + limit + ")", byClass(setup(mk({ type: "list", limit, items })).main, "list-more").length, 0);
  eq("no groups, no headings", byClass(setup(mk({ type: "list", items: [{ text: "a" }] })).main, "list-group").length, 0);
}

// note: tone class, screen-reader word only off info, optional title
{
  const { main } = setup(mk([{ type: "note", text: "Quiet **one**" }, { type: "note", title: "T2", text: "Careful", tone: "warn" }]));
  const notes = byClass(main, "note-body");
  eq("note classes", notes.map((n) => n.className), ["note-body note-info", "note-body note-warn"]);
  eq("note text and word", notes.map((n) => n.textContent), ["Quiet one", "Careful (warn)"]);
  eq("note title", byTag(main, "h2").map((h) => h.textContent).filter((t) => t === "T2"), ["T2"]);
}

// risks: severe, moderate, minor; stable; sort none keeps the written order
{
  const r = (risk, likelihood, impact) => ({ risk, likelihood, impact });
  const items = [r("min1", "low", "low"), r("sev1", "high", "high"), r("mod1", "medium", "medium"), r("sev2", "high", "high"), r("min2", "low", "medium"), r("mod2", "high", "low")];
  const names = (blk) => byClass(setup(mk(Object.assign({ type: "risks", items }, blk))).main, "name").map((n) => n.textContent);
  eq("risks sorted by default", names({}), ["sev1", "sev2", "mod1", "mod2", "min1", "min2"]);
  eq("sort severity", names({ sort: "severity" }), ["sev1", "sev2", "mod1", "mod2", "min1", "min2"]);
  eq("sort none", names({ sort: "none" }), ["min1", "sev1", "mod1", "sev2", "min2", "mod2"]);
}

// checklist: decided has a good check, its word and full-strength text
{
  const { main } = setup(mk({ type: "checklist", items: [{ text: "Use Postgres", status: "decided" }, { text: "Done thing", status: "done" }] }));
  const lis = byTag(byClass(main, "checklist")[0], "li");
  eq("decided class", lis.map((l) => l.className), ["st-decided", "st-done"]);
  eq("decided glyph", byClass(lis[0], "glyph").map((g) => [g.textContent, g.className]), [["✓", "glyph good"]]);
  eq("decided word", byClass(lis[0], "st")[0].textContent, "Decided");
}

// validation: the closed set
{
  const { Kit } = setup(mk({ type: "note", text: "x" }));
  const v = (b) => Kit.validateBlock(b).map((e) => e[0]);
  eq("limit zero", v({ type: "list", limit: 0, items: [] }), ["limit"]);
  eq("note needs text", v({ type: "note" }), ["text"]);
  eq("note tone", v({ type: "note", text: "x", tone: "neutral" }), ["tone"]);
  eq("risks sort", v({ type: "risks", sort: "likelihood", items: [{ risk: "a", likelihood: "low", impact: "low" }] }), ["sort"]);
  eq("list group is a string", v({ type: "list", items: [{ text: "a", group: 3 }] }), ["items[0].group"]);
  eq("bad link after the ordered marker", v({ type: "text", text: "1. [x](javascript:alert(1))" }), ["text"]);
  eq("bad link after ###", v({ type: "text", text: "### [x](ftp://a)" }), ["text"]);
  eq("good links after the markers", v({ type: "text", text: "1. [x](https://a.com)\n### **b** [y](http://b.com)" }), []);
}
console.log(JSON.stringify(bad));
