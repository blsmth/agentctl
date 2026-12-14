// Behaviour check of kit.js row grouping (span: half, third, two_thirds) and the emphasis class against a stub DOM.
// Prints a JSON list of failures ([] when all pass).
// Usage: node rows.js <kit.js>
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

const txtBlock = (span, emphasis) => { const b = { type: "text", text: "x" }; if (span) b.span = span; if (emphasis) b.emphasis = emphasis; return b; };
const page = (spans) => { const { main } = setup({ shape: "briefing", title: "T", blocks: spans.map((s) => txtBlock(s)).concat([sources]) }); return main; };
// the rows under main as "class:childCount", and plain blocks as "block"
const rows = (spans) => page(spans).children.filter((c) => /^(pair|cols3|cols21|cols12)/.test(c.className) || c.className.includes("block-text")).map((c) => (c.className.includes("block-text") ? "block" : c.className + ":" + c.children.length));

eq("half half", rows(["half", "half"]), ["pair:2"]);
eq("three thirds", rows(["third", "third", "third"]), ["cols3:3"]);
eq("two_thirds third", rows(["two_thirds", "third"]), ["cols21:2"]);
eq("third two_thirds is reversed", rows(["third", "two_thirds"]), ["cols12:2"]);
// kit.css hides every .rev on a branded page (the header revision line), so no row may carry that class
eq("no row class is rev", all(page(["third", "two_thirds", "two_thirds", "third", "third", "third", "third"]), (e) => e.className.split(" ").includes("rev")).length, 0);
eq("lone third", rows(["third"]), ["cols3:1"]);
eq("two thirds then full", rows(["third", "third", null]), ["cols3:2", "block"]);
eq("lone two_thirds", rows(["two_thirds"]), ["cols21:1"]);
eq("lone half stays plain", rows(["half"]), ["block"]);
eq("two rows in a row", rows(["third", "third", "third", "two_thirds", "third"]), ["cols3:3", "cols21:2"]);
eq("mixed spans do not share a row", rows(["half", "third", "third", "third"]), ["block", "cols3:3"]);
eq("third third then two_thirds", rows(["third", "third", "two_thirds", "third"]), ["cols3:2", "cols21:2"]);

{
  const { main } = setup({ shape: "briefing", title: "T", blocks: [txtBlock(null, "strong"), txtBlock(null, "quiet"), sources] });
  eq("strong without a title is an error card", byClass(main, "error-card").length, 1);
}
{
  const { main } = setup({ shape: "briefing", title: "T", blocks: [Object.assign(txtBlock(null, "strong"), { title: "Key" }), txtBlock(null, "quiet"), sources] });
  eq("em-strong", byClass(main, "em-strong").length, 1);
  eq("em-quiet without a title", byClass(main, "em-quiet").length, 1);
}

console.log(JSON.stringify(bad));
