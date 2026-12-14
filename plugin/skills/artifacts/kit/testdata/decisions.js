// Behaviour check of kit.js's decisions block against a tiny stub DOM: the
// message a tapped option posts (inline markup stripped), hoisting under the
// header, the default status chip, and when buttons give way to an options
// line (standalone, branded, print). Prints a JSON list of failures ([] when
// all pass).
// Usage: node decisions.js <kit.js>
"use strict";
const fs = require("fs");
const vm = require("vm");

class El {
  constructor(tag) { this.tag = tag; this.children = []; this.listeners = {}; this.attrs = {}; this.className = ""; this._text = ""; }
  get textContent() { return this._text + this.children.map((c) => c.textContent).join(""); }
  set textContent(v) { this._text = String(v); this.children = []; }
  append(...kids) { for (const k of kids) { const n = typeof k === "string" ? Object.assign(new El("#text"), { _text: k }) : k; n.parent = n.parentNode = this; this.children.push(n); } }
  replaceChildren(...kids) { this.children = []; this.append(...kids); }
  prepend(k) { this.children.unshift(k); }
  insertBefore(k, ref) { const i = ref ? this.children.indexOf(ref) : -1; if (i < 0) this.children.push(k); else this.children.splice(i, 0, k); }
  get nextSibling() { const sib = this.parent ? this.parent.children : []; return sib[sib.indexOf(this) + 1] || null; }
  setAttribute(k, v) { this.attrs[k] = v; }
  removeAttribute(k) { delete this.attrs[k]; }
  hasAttribute(k) { return k in this.attrs; }
  focus() { this.focused = true; }
  select() { this.selected = true; }
  addEventListener(t, f) { (this.listeners[t] = this.listeners[t] || []).push(f); }
}

function setup(spec, opts) {
  opts = opts || {};
  const main = new El("main");
  const html = new El("html");
  if (opts.branded) html.setAttribute("data-light", "");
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
  const posted = [];
  const window = { document, matchMedia: (q) => ({ matches: q === "print" ? !!opts.print : false, addEventListener() {}, addListener() {} }), location: Object.assign({ search: "", origin: "https://h.example", pathname: "/" }, opts.location), setTimeout() {}, addEventListener() {} };
  if (opts.clipboard) window.navigator = { clipboard: { writeText: (t) => { opts.clipboard.push(t); return Promise.resolve(); } } };
  window.parent = opts.standalone ? window : { postMessage: (m, o) => posted.push([m, o]) };
  const sandbox = { window, document, Intl, Promise, getComputedStyle: () => ({ getPropertyValue: () => "" }) };
  vm.createContext(sandbox);
  vm.runInContext(fs.readFileSync(process.argv[2], "utf8"), sandbox);
  return { main, Kit: window.Kit, posted };
}

const bad = [];
function eq(name, got, want) { if (JSON.stringify(got) !== JSON.stringify(want)) bad.push([name, want, got]); }
const all = (el, pred) => { const out = []; (function walk(e) { Array.prototype.forEach.call(e.children, (c) => { if (pred(c)) out.push(c); walk(c); }); })(el); return out; };
const byClass = (el, cls) => all(el, (c) => c.className && c.className.split(" ").includes(cls));

const sources = { type: "sources", items: [{ label: "log" }] };
const dec = (items, extra) => Object.assign({ type: "decisions", items }, extra);
const mk = (blocks, extra) => Object.assign({ kind: "report", title: "T", date: "2026-12-09", blocks }, extra);
const item = (o) => Object.assign({ text: "Cut backups to 7 days", options: ["Approve", "Discuss"], recommended: "Approve" }, o);

{
  const { Kit } = setup(mk([dec([item()]), sources]));
  eq("message for bold, code and a link", Kit.decisionMessage(2, 'Use **fast** `--mode=x` per [the plan](https://example.com/p) "now"', "Approve"),
    'Decision 2 "Use fast --mode=x per the plan "now"": Approve');
  eq("message joins lines", Kit.decisionMessage(1, "a\nb", "No"), 'Decision 1 "a b": No');
}

{
  const spec = mk([{ type: "text", text: "x" }, sources, dec([item({ text: "Do **it**" }), item({ text: "Second", due: "2026-12-01", owner: "sam", detail: "Because." }), { text: "Done", status: "decided", answer: "Approved" }])]);
  const { main, Kit, posted } = setup(spec);
  eq("spec validates", Kit.validate(spec), []);
  Kit.render();
  eq("no error cards", byClass(main, "error-card").length, 0);
  eq("decisions come right after the header", main.children.map((c) => c.className).slice(0, 2), ["page-head", "block decisions open"]);
  eq("heading counts open items", byClass(main, "dec-head")[0].textContent, "Decisions needed · 2");
  eq("default status chip", byClass(main, "status")[0].className + "|" + byClass(main, "status")[0].textContent, "status warn|2 decisions needed");
  eq("overdue is flagged", byClass(main, "dec-meta")[0].textContent, "Because. · Owner: sam · by Dec 1, 2026 (overdue)");
  eq("decided item shows its answer", byClass(main, "dec-answer")[0].textContent, "Approved");
  const btns = byClass(main, "dec-btn");
  eq("buttons", btns.map((b) => b.textContent), ["Approve (recommended)", "Discuss", "Approve (recommended)", "Discuss"]);
  btns[3].listeners.click[0]();
  eq("click posts the feedback message", posted, [[{ type: "agentctl:feedback", text: 'Decision 2 "Second": Discuss' }, "*"]]);
}

{
  const spec = mk([dec([{ text: "Done", status: "decided", answer: "Yes" }]), sources], { status: { text: "Fine", tone: "good" } });
  const { main } = setup(spec);
  main.children.length; // render ran at load
  eq("all decided: plain heading", byClass(main, "dec-head")[0].textContent, "Decisions");
  eq("all decided: no tint", main.children[1].className, "block decisions");
  eq("a spec status wins", byClass(main, "status")[0].textContent, "Fine");
}

for (const [name, opts] of [["branded", { branded: true }], ["print", { print: true }]]) {
  const spec = mk([dec([item()]), sources]);
  const { main } = setup(spec, opts);
  eq(name + ": no buttons", byClass(main, "dec-btn").length, 0);
  eq(name + ": options line", byClass(main, "dec-line")[0].textContent, "Options: Approve (recommended) · Discuss");
  eq(name + ": line is visible", byClass(main, "dec-line")[0].className, "dec-line");
}

{
  const { main } = setup(mk([dec([item()]), dec([item()]), sources]));
  eq("a second decisions block is an error card (and a spec problem)", byClass(main, "error-card").length, 2);
}

{
  // standalone: the click renders a copy box after the button row; a second option replaces the text
  const copied = [];
  const { main, posted } = setup(mk([dec([item()]), sources]), { standalone: true, location: { pathname: "/a/abc/latest/" }, clipboard: copied });
  const btns = byClass(main, "dec-btn");
  eq("standalone: buttons show", btns.length, 2);
  eq("standalone: nothing in the box before a click", byClass(main, "send-fallback").length, 0);
  byClass(main, "dec-btns")[0].children.forEach = undefined; // a real HTMLCollection has no forEach
  btns[1].listeners.click[0]();
  const li = byClass(main, "dec-item")[0], boxes = byClass(main, "send-fallback");
  eq("standalone: nothing posted", posted, []);
  eq("standalone: one box, right after the button row", [boxes.length, li.children[li.children.indexOf(boxes[0]) - 1].className], [1, "dec-btns"]);
  eq("standalone: exact message", byClass(boxes[0], "send-text")[0].value, 'Decision 1 "Cut backups to 7 days": Discuss');
  eq("standalone: readonly, focused, selected", [byClass(boxes[0], "send-text")[0].hasAttribute("readonly"), byClass(boxes[0], "send-text")[0].focused, byClass(boxes[0], "send-text")[0].selected], [true, true, true]);
  eq("standalone: copy button", byClass(boxes[0], "send-copy")[0].textContent, "Copy");
  eq("standalone: app link", byClass(boxes[0], "send-open")[0].children[0].href, "https://h.example/#/artifacts/abc");
  const lnk = byClass(boxes[0], "send-open")[0].children[0];
  eq("standalone: link navigates in the same tab", [lnk.target, lnk.rel], [undefined, undefined]);
  eq("standalone: not-sent wording", byClass(boxes[0], "send-open")[0].textContent, "Not sent from here. Copy it, or open this page in the app to send it.");
  eq("standalone: chosen option is marked", btns.map((b) => b.attrs["aria-pressed"]), ["false", "true"]);
  byClass(boxes[0], "send-copy")[0].listeners.click[0]();
  eq("standalone: copy writes the text", copied, ['Decision 1 "Cut backups to 7 days": Discuss']);
  btns[0].listeners.click[0]();
  eq("standalone: mark follows the click", btns.map((b) => b.attrs["aria-pressed"]), ["true", "false"]);
  eq("standalone: second click reuses the box", [byClass(main, "send-fallback").length, byClass(main, "send-text")[0].value], [1, 'Decision 1 "Cut backups to 7 days": Approve']);
  eq("standalone: options line stays hidden", byClass(main, "dec-line")[0].className, "dec-line alt");
}

{
  const { main, posted } = setup(mk([dec([item()]), sources]), { location: { pathname: "/a/abc/latest/" } });
  byClass(main, "dec-btn")[0].listeners.click[0]();
  eq("viewer: posts, no box", [posted.length, byClass(main, "send-fallback").length], [1, 0]);
}

{
  const { main } = setup(mk([dec([item()]), sources]), { standalone: true, location: { pathname: "/tmp/page.html" } });
  byClass(main, "dec-btn")[0].listeners.click[0]();
  eq("no app link: only the not-sent line", byClass(main, "send-open")[0].textContent, "Not sent from here. Copy it.");
}

{
  const { Kit } = setup(mk([sources]));
  const link = (pathname) => Kit.appLink({ origin: "https://h.example", pathname });
  eq("app link: latest", link("/a/abc/latest/"), "https://h.example/#/artifacts/abc");
  eq("app link: version file keeps the revision", link("/a/abc/3/m/x.html"), "https://h.example/#/artifacts/abc/3");
  eq("app link: token keeps the revision", link("/a/t/tok/abc/2/"), "https://h.example/#/artifacts/abc/2");
  eq("app link: latest has no revision", link("/a/abc/latest/m/x.html"), "https://h.example/#/artifacts/abc");
  eq("app link: no match", link("/tmp/page.html"), "");
  eq("app link: no match (root)", link("/"), "");
}

process.stdout.write(JSON.stringify(bad));
