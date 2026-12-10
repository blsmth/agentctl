// Behaviour check of kit.js's sections against a tiny stub DOM: slugs and numbering as a pure function,
// when the contents list shows, the section wrappers, h3 block titles inside them, sources outside the last
// section, and what choosing a contents entry does. Prints a JSON list of failures ([] when all pass).
// Usage: node sections.js <kit.js>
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
  return { main, Kit: window.Kit, location };
}

const bad = [];
function eq(name, got, want) { if (JSON.stringify(got) !== JSON.stringify(want)) bad.push([name, want, got]); }
const all = (el, pred) => { const out = []; walk(el, (e) => { if (pred(e)) out.push(e); }); return out; };
const byClass = (el, cls) => all(el, (e) => e.className.split(" ").includes(cls));

const sec = (title, extra) => Object.assign({ type: "section", title }, extra);
const text = (t, extra) => Object.assign({ type: "text", title: t, text: "x" }, extra);
const sources = { type: "sources", items: [{ label: "log" }] };
const mk = (blocks, extra) => Object.assign({ kind: "report", title: "T", blocks }, extra);

{
  const { Kit } = setup(mk([]));
  const o = Kit.outline([sec("Unit economics"), text("a"), sec("Unit economics", { numbered: false }), sec("Unit economics"), sec("!!!"), sec("???"), sec("  Café & Bar: 2025/26  ")]);
  eq("slugs", o.map((x) => x.slug), ["unit-economics", "unit-economics-2", "unit-economics-3", "section", "section-2", "caf-bar-2025-26"]);
  eq("numbers skip unnumbered", o.map((x) => x.num), [1, null, 2, 3, 4, 5]);
  eq("block indexes", o.map((x) => x.index), [0, 2, 3, 4, 5, 6]);
  const long = Kit.outline([sec("A very long section title that is well past forty characters and keeps going")])[0].slug;
  eq("long slug is cut at 40 without a trailing dash", [long.length <= 40, /-$/.test(long), long], [true, false, "a-very-long-section-title-that-is-well-p"]);
  eq("a duplicate of a long slug gets a suffix", Kit.outline([sec("x".repeat(60)), sec("x".repeat(60))]).map((x) => x.slug), ["x".repeat(40), "x".repeat(40) + "-2"]);
  eq("a page with sources keeps the sources slug", Kit.outline([sec("Sources")], true)[0].slug, "sources-2");
  eq("an invalid section is skipped", Kit.outline([{ type: "section" }, sec("Ok")]).map((x) => x.title), ["Ok"]);
}

{
  const { Kit } = setup(mk([]));
  const cases = [
    ["no sections", {}, 0, false], ["3 sections auto", {}, 3, false], ["4 sections auto", {}, 4, true], ["3 sections on", { toc: "on" }, 3, true],
    ["0 sections on", { toc: "on" }, 0, false], ["off", { toc: "off" }, 6, false], ["dashboard auto", { kind: "dashboard" }, 6, false],
    ["dashboard on", { kind: "dashboard", toc: "on" }, 2, true], ["explicit auto", { toc: "auto" }, 5, true],
  ];
  cases.forEach(([n, spec, count, want]) => eq("toc shows: " + n, Kit.showToc(spec, count), want));
}

{
  const blocks = [text("Front"), sec("One"), text("Alpha", { collapsed: true }), text("Beta"), sec("Two", { text: "Intro" }), text("Gamma", { tab: "A" }), text("Delta", { tab: "B" }), sec("Three"), sec("Four", { numbered: false }), sources];
  const spec = mk(blocks);
  const { main, Kit } = setup(spec);
  eq("spec validates", Kit.validate(spec), []);
  Kit.render();
  eq("no error cards", byClass(main, "error-card").length, 0);
  eq("main classes", main.className, "has-sections has-toc");
  const kids = main.children;
  eq("front matter first, after the header and contents", kids.map((c) => c.className.split(" ")[0] + (c.id ? "#" + c.id : "")),
    ["page-head", "toc", "toc", "block", "sec#s-one", "sec#s-two", "sec#s-three", "sec#s-four", "block#sources"]);
  const secs = kids.filter((c) => c.className === "sec");
  eq("sec titles", secs.map((s) => s.children[0].textContent), ["1One", "2Two", "3Three", "Four"]);
  eq("section number span", byClass(secs[0], "sec-n").map((e) => e.textContent), ["1"]);
  eq("unnumbered has no number", byClass(secs[3], "sec-n").length, 0);
  eq("intro paragraph", byClass(secs[1], "sec-intro").map((e) => e.textContent), ["Intro"]);
  eq("sources is not inside a section", secs.some((s) => all(s, (e) => e.id === "sources").length > 0), false);
  eq("block titles inside a section are h3", all(secs[0], (e) => e.tag === "h3").map((e) => e.textContent), ["Beta"]);
  eq("a collapsed block keeps its summary", all(secs[0], (e) => e.tag === "summary").map((e) => e.textContent), ["Alpha"]);
  eq("tab labels inside a section are h3", all(secs[1], (e) => e.className === "tab-label").map((e) => e.tag), ["h3", "h3"]);
  eq("front matter titles stay h2", all(kids[3], (e) => e.tag === "h2").map((e) => e.textContent), ["Front"]);
  eq("sources title stays h2", all(kids[8], (e) => e.tag === "h2").length, 1);

  const m = kids[1], rail = kids[2];
  eq("contents elements", [m.tag, m.className, rail.tag, rail.className], ["details", "toc toc-m", "nav", "toc toc-rail"]);
  eq("summary", m.children[0].children.map((c) => c.textContent), ["Contents", "4 sections"]);
  const links = all(rail, (e) => e.tag === "a");
  eq("rail entries", links.map((a) => a.textContent), ["1One", "2Two", "3Three", "Four", "Sources"]);
  eq("rail hrefs", links.map((a) => a.href), ["#s-one", "#s-two", "#s-three", "#s-four", "#sources"]);

  const a = all(m, (e) => e.tag === "a")[1];
  m.open = true;
  a.listeners.click[0]({ preventDefault() {} });
  eq("choosing an entry closes the list", m.open, false);
  eq("and scrolls to the section", secs[1].scrolled, 1);
}

{
  const { main, Kit } = setup(mk([text("Front"), sec("One"), text("A"), sec("Two"), text("B"), sec("Three"), sources]));
  Kit.render();
  eq("3 sections on auto: no contents, still sections", [main.className, byClass(main, "toc").length, byClass(main, "sec").length], ["has-sections", 0, 3]);
}

{
  const { main, Kit } = setup(mk([text("Front"), sources]));
  Kit.render();
  eq("0 sections: no change to the page", [main.className, byClass(main, "sec").length, byClass(main, "toc").length, all(main, (e) => e.tag === "h3").length], ["", 0, 0, 0]);
}

{
  const { main, Kit } = setup(mk([sec("One"), text("A"), sec("Two"), sources], { kind: "dashboard", toc: "on" }));
  Kit.render();
  eq("a dashboard can carry sections and a contents list", main.className, "dashboard has-sections has-toc");
}

{
  const { main, Kit, location } = setup(mk([sec("One"), sec("Two"), text("A"), sources]), "#s-two");
  Kit.render();
  const two = all(main, (e) => e.id === "s-two")[0];
  eq("a hash on load scrolls to its section", two.scrolled, 1);
  const miss = setup(mk([sec("One"), sources]), "#nope");
  miss.Kit.render();
  eq("a hash to a missing id does nothing", all(miss.main, (e) => e.scrolled > 0).length, 0);
  eq("hash stays", location.hash, "#s-two");
}

{
  const spec = mk([sec("One"), text("Hidden", { collapsed: true }), { type: "sources", title: "Refs", collapsed: true, items: [{ label: "log" }] }]);
  const closed = setup(spec, "");
  closed.Kit.render();
  eq("a collapsed block starts closed", all(closed.main, (e) => e.tag === "details").map((d) => d.open), [false, false]);
  const { main, Kit } = setup(spec, "#sources");
  Kit.render();
  eq("a hash into a collapsed block opens it", all(main, (e) => e.tag === "details").map((d) => d.open), [false, true]);
  eq("and scrolls to it", all(main, (e) => e.id === "sources").map((e) => e.scrolled), [1]);
}

{
  const spec = mk([sec("One"), text("a", { tab: "A" }), text("b", { tab: "B" }), sec("Two"), text("c", { tab: "C" }), text("d", { tab: "D" })]);
  const { main, Kit } = setup(spec);
  eq("tabs in two sections validate", Kit.validate(spec), []);
  Kit.render();
  const secs = byClass(main, "sec");
  eq("each section holds its own tab strip", secs.map((x) => byClass(x, "tabs-block").length), [1, 1]);
  eq("no error cards", byClass(main, "error-card").length, 0);
}

{
  const dec = { type: "decisions", items: [{ text: "Approve the plan", options: ["Approve", "Discuss"] }, { text: "Done already", status: "decided", answer: "Yes" }] };
  const spec = mk([text("Front"), sec("One"), dec, sec("Two"), sec("Three"), sec("Four"), sources]);
  const { main, Kit } = setup(spec);
  eq("spec validates", Kit.validate(spec), []);
  Kit.render();
  eq("no error cards", byClass(main, "error-card").length, 0);
  eq("decisions box, then contents, then the page", main.children.slice(0, 5).map((c) => (c.className.includes("decisions") ? "decisions" : c.className.split(" ")[0])), ["page-head", "decisions", "toc", "toc", "block"]);
  const rail = byClass(main, "toc-rail")[0];
  const links = all(rail, (e) => e.tag === "a");
  eq("Decisions needed leads with its open count", links.map((a) => a.textContent), ["Decisions needed1", "1One", "2Two", "3Three", "4Four", "Sources"]);
  eq("the entry points at the box", [links[0].href, byClass(main, "decisions")[0].id], ["#decisions", "decisions"]);
  eq("summary counts sections only", byClass(main, "toc-count")[0].textContent, "4 sections");
  const none = setup(mk([sec("One"), sec("Two"), sec("Three"), sec("Four"), sources]));
  none.Kit.render();
  eq("no decisions block, no entry", all(byClass(none.main, "toc-rail")[0], (e) => e.tag === "a").map((a) => a.href)[0], "#s-one");
  eq("a section titled Decisions gets decisions-2", Kit.outline([dec, sec("Decisions")])[0].slug, "decisions-2");
}

process.stdout.write(JSON.stringify(bad));
