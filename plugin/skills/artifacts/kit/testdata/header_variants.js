// Behaviour check of kit.js's header variants, decisions.place and the ask chip against a tiny stub DOM:
// the default header per style, the DOM of each variant, where the decisions box lands, and when the chip shows.
// Prints a JSON list of failures ([] when all pass).
// Usage: node header_variants.js <kit.js>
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

const sec = (title, extra) => Object.assign({ type: "section", title }, extra);
const text = (t, extra) => Object.assign({ type: "text", title: t, text: "x" }, extra);
const sources = { type: "sources", items: [{ label: "log" }] };
const dec = (extra, n) => Object.assign({ type: "decisions", items: Array.from({ length: n || 1 }, (_, i) => ({ text: "Q" + i, options: ["Yes", "No"] })) }, extra);
const mk = (extra, blocks) => Object.assign({ shape: "briefing", title: "The title", blocks: blocks || [text("a"), sources] }, extra);

// the header each style opens with, and an explicit header beating it
{
  const { Kit } = setup(mk());
  const want = { quiet: "standard", technical: "compact", editorial: "masthead", poster: "band", memo: "memo" };
  Object.keys(want).forEach((st) => eq("default header for " + st, Kit.headerVariant(mk({ theme: { style: st } })), want[st]));
  eq("no theme", Kit.headerVariant(mk()), "standard");
  eq("explicit beats the style", Kit.headerVariant(mk({ theme: { style: "editorial", header: "compact" } })), "compact");
  ["standard", "compact", "masthead", "band", "memo"].forEach((hd) => eq("header " + hd + " validates", Kit.validate(mk({ theme: { header: hd } })), []));
  eq("bad header", Kit.validate(mk({ theme: { header: "banner" } })).map((e) => e[0]), ["theme.header"]);
  eq("to too long", Kit.validate(mk({ to: "x".repeat(81) })).map((e) => e[0]), ["to"]);
  eq("to at the limit", Kit.validate(mk({ to: "x".repeat(80) })), []);
  eq("bad place", Kit.validateBlock(dec({ place: "bottom" })).map((e) => e[0]), ["place"]);
}

// the default place: shape picks it, the older kind keeps the top
{
  const { Kit } = setup(mk());
  const d = dec();
  const table = [["briefing", "top"], ["board", "top"], ["scorecard", "inline"], ["comparison", "inline"], ["story", "end"], ["timeline", "end"], ["gallery", "end"]];
  table.forEach(([shape, want]) => eq("place default for " + shape, Kit.decisionsPlace({ shape }, d), want));
  ["report", "dashboard", "comparison", "diagram"].forEach((kind) => eq("kind-only " + kind + " keeps the top", Kit.decisionsPlace({ kind }, d), "top"));
  eq("explicit place beats the shape", Kit.decisionsPlace({ shape: "story" }, dec({ place: "top" })), "top");
  eq("explicit place on a kind-only spec", Kit.decisionsPlace({ kind: "report" }, dec({ place: "end" })), "end");
}

// the chip: place x block index x open count
{
  const { Kit } = setup(mk());
  const chip = (spec) => { const c = Kit.askChip(spec); return c && c.text; };
  const two = [text("a"), text("b")];
  eq("top: no chip", chip(mk({}, two.concat([dec({ place: "top" })]))), null);
  eq("end after two blocks", chip(mk({}, two.concat([dec({ place: "end" })]))), "1 decision for you");
  eq("plural", chip(mk({}, two.concat([dec({ place: "end" }, 3)]))), "3 decisions for you");
  eq("inline at index 2", chip(mk({}, two.concat([dec({ place: "inline" })]))), "1 decision for you");
  eq("inline after collapsed block", chip(mk({}, [text("a", { collapsed: true }), dec({ place: "inline" }), text("b")])), "1 decision for you");
  eq("inline at index 0", chip(mk({}, [dec({ place: "inline" }), text("a")])), null);
  eq("gallery moves decision behind content", chip(mk({ shape: "gallery" }, [dec(), text("a")])), "1 decision for you");
  eq("end with only sources", chip(mk({ shape: "gallery" }, [dec(), sources])), null);
  eq("end with two content blocks and sources", chip(mk({}, two.concat([dec({ place: "end" }), sources]))), "1 decision for you");
  eq("no open decisions", chip(mk({}, two.concat([dec({ place: "end", items: [{ text: "Q", status: "decided", answer: "A" }] })]))), null);
  eq("kind-only keeps the top, so no chip", chip({ kind: "report", title: "T", blocks: two.concat([dec()]) }), null);
  eq("shape default end gives a chip", chip(mk({ shape: "story" }, two.concat([dec()]))), "1 decision for you");
  eq("no decisions block", chip(mk({}, two)), null);
}

// what each header renders
function render(spec, attrs) {
  const s = setup(spec);
  Object.keys(attrs || {}).forEach((k) => s.root.setAttribute(k, attrs[k]));
  s.Kit.render();
  return s;
}
const rich = { label: "Security review", status: { text: "Open", tone: "warn" }, summary: "The lede.", author: "R. Okafor", date: "2026-12-14", scope: "read-only", to: "Priya and Tom" };
const blocks3 = [text("a"), text("b"), text("c"), dec({ place: "end" }, 2), sources];
{
  const { main } = render(mk(Object.assign({ theme: { header: "compact" } }, rich), blocks3));
  const head = main.children[0];
  eq("compact: header class", cls(head), "head-compact");
  eq("compact: parts in order", head.children.map(cls), ["", "status", "meta", "lede", "askchip"]);
  eq("compact: the label leads the title", head.children[0].textContent, "Security review: The title");
  eq("compact: meta has for <to>", byClass(head, "meta")[0].textContent, "Dec 14, 2026 · R. Okafor · for Priya and Tom · read-only");
  eq("compact: chip text and link", [byClass(head, "askchip")[0].textContent, byClass(head, "askchip")[0].href], ["2 decisions for you ↓", "#decisions"]);
  eq("compact: one h1", all(main, (e) => e.tag === "h1").length, 1);
  const t = render(mk({ label: "The title", theme: { header: "compact" } })).main.children[0];
  eq("compact: a title that holds the label is not prefixed", t.children[0].textContent, "The title");
}
{
  const { main } = render(mk(Object.assign({ theme: { header: "masthead" } }, rich), blocks3));
  const head = main.children[0];
  eq("masthead: parts in order", head.children.map(cls), ["kicker", "", "lede", "byline", "byline", "askchip"]);
  eq("masthead: first byline", head.children[3].textContent, "OpenDec 14, 2026 · R. Okafor · for Priya and Tom");
  eq("masthead: second byline holds the scope", head.children[4].textContent, "read-only");
}
{
  const { main, body } = render(mk(Object.assign({ theme: { header: "band" } }, rich), blocks3));
  eq("band: before main, outside it", body.children.map((c) => c.tag + "." + cls(c)), ["header.head-band", "main."]);
  eq("band: main does not hold the header", main.children.some((c) => cls(c) === "head-band"), false);
  const band = body.children[0], inner = band.children[0];
  eq("band: inner parts", inner.children.map(cls), ["eyebrow", "", "lede", "meta"]);
  eq("band: eyebrow holds label, status and chip", byClass(inner, "eyebrow")[0].children.map(cls), ["label", "status", "askchip"]);
  const again = render(mk({ theme: { header: "band" } }));
  again.Kit.render();
  eq("band: a second render leaves one band", again.body.children.filter((c) => cls(c) === "head-band").length, 1);
}
{
  const { main } = render(mk(Object.assign({ theme: { header: "memo" } }, rich), blocks3));
  const head = main.children[0];
  eq("memo: parts in order", head.children.map(cls), ["memo-word", "", "memo-flags", "lede"]);
  eq("memo: word", head.children[0].textContent, "Security review");
  const dl = head.children[1];
  eq("memo: rows", dl.children.filter((c) => c.tag === "dt").map((c) => c.textContent), ["To", "From", "Date", "Scope", "Re"]);
  eq("memo: Re holds the h1", dl.children[dl.children.length - 1].children[0].tag, "h1");
  const bare = render(mk({ theme: { header: "memo" }, author: "A" })).main.children[0];
  eq("memo: no to, no row; no label, Memo", [bare.children[0].textContent, bare.children[1].children.filter((c) => c.tag === "dt").map((c) => c.textContent)], ["Memo", ["From", "Re"]]);
}
{
  const { main } = render(mk(Object.assign({ theme: { header: "standard" } }, rich), blocks3));
  const head = main.children[0];
  eq("standard: eyebrow holds label, status and chip", byClass(head, "eyebrow")[0].children.map(cls), ["label", "status", "askchip"]);
  eq("standard: for <to> in the meta line", byClass(head, "meta")[0].textContent, "Dec 14, 2026 · R. Okafor · for Priya and Tom · read-only");
  // with no status of its own, the chip stands in for the automatic "decisions needed" status
  const auto = render(mk({ shape: "story" }, blocks3)).main.children[0];
  eq("chip replaces the automatic status", [byClass(auto, "status").length, byClass(auto, "askchip").length], [0, 1]);
  const topped = render(mk({}, [text("a"), dec(), sources])).main.children[0];
  eq("a top box keeps the automatic status and no chip", [byClass(topped, "status").length, byClass(topped, "askchip").length], [1, 0]);
}

// no chip in print or on a branded page
{
  const print = setup(mk({}, blocks3));
  print.location.search = "?print=1";
  print.Kit.render();
  eq("print: no chip", byClass(print.main, "askchip").length, 0);
  const branded = render(mk({}, blocks3.concat([])), { "data-light": "" }).main.children[0];
  eq("branded: no chip", byClass(branded, "askchip").length, 0);
}

// where the box lands
const order = (main) => main.children.map((c) => (c.className.includes("decisions") ? "decisions" : cls(c)));
{
  const end = render(mk({ theme: { header: "standard" } }, [text("a"), text("b"), dec({ place: "end" }), sec("S"), text("c"), sources])).main;
  eq("end: after the last section, before the sources", order(end), ["page-head", "block", "block", "sec", "decisions", "block"]);
  eq("end: the box keeps its id", byClass(end, "decisions")[0].id, "decisions");
  const inline = render(mk({}, [text("a"), sec("S"), dec({ place: "inline" }), text("c"), sources])).main;
  eq("inline: where it sits, inside the section", all(inline, (e) => e.className.includes("decisions")).map((e) => e.parentNode.className.split(" ")[0]), ["sec"]);
  eq("inline: id", byClass(inline, "decisions")[0].id, "decisions");
  const top = render(mk({}, [text("a"), dec({ place: "top" }), sources])).main;
  eq("top: under the header", order(top).slice(0, 2), ["page-head", "decisions"]);
  const old = render({ kind: "report", title: "T", blocks: [text("a"), text("b"), text("c"), dec(), sources] }).main;
  eq("kind-only: still under the header", order(old).slice(0, 2), ["page-head", "decisions"]);
  const toc = render(mk({ toc: "on" }, [sec("One"), dec({ place: "end" }), sec("Two"), sources])).main;
  eq("a contents entry reaches an end box", all(byClass(toc, "toc-rail")[0], (e) => e.tag === "a").map((a) => a.href), ["#s-one", "#s-two", "#decisions", "#sources"]);
  const mid = render(mk({ toc: "on" }, [sec("One"), dec({ place: "inline" }), sec("Two"), sources])).main;
  eq("a contents entry reaches an inline box in order", all(byClass(mid, "toc-rail")[0], (e) => e.tag === "a").map((a) => a.href), ["#s-one", "#decisions", "#s-two", "#sources"]);
}
// the stale banner sits above every variant
{
  const old = Object.assign({ date: "2020-01-01T00:00:00Z", stale_after: "1d" }, {});
  ["standard", "compact", "masthead", "memo"].forEach((hd) => {
    const { main } = render(mk(Object.assign({ theme: { header: hd } }, old)));
    eq("stale first in " + hd, cls(main.children[0].children[0]), "stale");
  });
  const { main, body } = render(mk(Object.assign({ theme: { header: "band" } }, old)));
  eq("stale banner sits above the band, outside main", body.children.map((c) => c.tag + "." + cls(c)), ["div.head-stale", "header.head-band", "main."]);
  eq("the banner is in the wrapper", cls(body.children[0].children[0]), "stale");
  eq("main starts with the page", main.children.some((c) => cls(c) === "stale"), false);
  const again = render(mk(Object.assign({ theme: { header: "band" } }, old)));
  again.Kit.render();
  eq("a second render leaves one banner", again.body.children.filter((c) => cls(c) === "head-stale").length, 1);
}

{
  const date = "2020-01-01";
  const timeline = { type: "timeline", items: [{ date, title: "Review", state: "now" }] };
  const { main } = render(mk({ shape: "timeline", date, status: rich.status }, [timeline, dec({}, 2)]));
  eq("timeline snapshot", byClass(main, "now-word").map(e => e.textContent), ["At snapshot"]);
  eq("timeline status", byClass(main, "status").map(e => e.textContent), ["Open"]);
  eq("timeline link", byClass(main, "askchip").map(e => [e.href, e.textContent]), [["#decisions", "2 decisions for you ↓"]]);
}
{
  const stat = { label: "Errors", value: 0.9, format: "percent", delta: 0.5, trend: "bad" };
  const { main } = render(mk({}, [
    { type: "hero", variant: "stat", items: [stat] },
    { type: "kpis", items: [{ ...stat, delta: -0.5, trend: "good" }, { ...stat, delta: 0 }, { ...stat, delta: "+125%" }] },
  ]));
  eq("hero points", byClass(main, "hero-delta").map(e => e.textContent), ["▲ +0.5 pp (bad)"]);
  eq("tile points", byClass(main, "delta").map(e => e.textContent), ["▼ -0.5 pp (good)", "no change", "▲ +125% (bad)"]);
}
process.stdout.write(JSON.stringify(bad));
