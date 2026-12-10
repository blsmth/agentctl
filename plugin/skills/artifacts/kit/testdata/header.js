// Behaviour check of kit.js's page header against a tiny stub DOM: the age and
// stale logic as a pure function with an injected clock, the eyebrow row, the
// meta line with age and "compared with", the revision line, and what print
// (?print=1 style) leaves out. Prints a JSON list of failures ([] when all pass).
// Usage: node header.js <kit.js>
"use strict";
const fs = require("fs");
const vm = require("vm");

class El {
  constructor(tag) { this.tag = tag; this.children = []; this.listeners = {}; this.attrs = {}; this.className = ""; this._text = ""; }
  get textContent() { return this._text + this.children.map((c) => c.textContent).join(""); }
  set textContent(v) { this._text = String(v); this.children = []; }
  append(...kids) { for (const k of kids) this.children.push(typeof k === "string" ? Object.assign(new El("#text"), { _text: k }) : k); }
  replaceChildren(...kids) { this.children = []; this.append(...kids); }
  prepend(k) { this.children.unshift(k); }
  setAttribute(k, v) { this.attrs[k] = v; }
  removeAttribute(k) { delete this.attrs[k]; }
  hasAttribute(k) { return k in this.attrs; }
  addEventListener() {}
}

function setup(spec, print) {
  const main = new El("main");
  const document = {
    getElementById: (id) => (id === "spec" ? { textContent: JSON.stringify(spec) } : id === "kit-main" ? main : null),
    querySelector: () => main,
    querySelectorAll: () => [],
    createElement: (t) => new El(t),
    createElementNS: (ns, t) => new El(t),
    createTextNode: (s) => Object.assign(new El("#text"), { _text: s }),
    documentElement: new El("html"),
    body: new El("body"),
    head: new El("head"),
    title: "",
  };
  const window = { document, matchMedia: (q) => ({ matches: q === "print" ? print : false, addEventListener() {}, addListener() {} }), location: { search: "" }, addEventListener() {} };
  const sandbox = { window, document, Intl, Promise, getComputedStyle: () => ({ getPropertyValue: () => "" }) };
  vm.createContext(sandbox);
  vm.runInContext(fs.readFileSync(process.argv[2], "utf8"), sandbox);
  return { main, Kit: window.Kit };
}

const bad = [];
function eq(name, got, want) { if (JSON.stringify(got) !== JSON.stringify(want)) bad.push([name, want, got]); }
const byClass = (el, cls) => { const out = []; (function walk(e) { e.children.forEach((c) => { if (c.className && c.className.split(" ").includes(cls)) out.push(c); walk(c); }); })(el); return out; };

const H = 3600000;
const sources = { type: "sources", items: [{ label: "log" }] };
const mk = (extra) => Object.assign({ kind: "report", title: "T", blocks: [{ type: "text", text: "x" }, sources] }, extra);
const T0 = Date.parse("2026-12-09T07:33:00Z");

{
  const { Kit } = setup(mk({}), false);
  const spec = { date: "2026-12-09T07:33:00Z", stale_after: "36h" };
  eq("9 h old is fresh", Kit.freshness(spec, T0 + 9 * H), { age: "9 h ago", stale: null });
  eq("36 h exactly is not stale", Kit.freshness(spec, T0 + 36 * H).stale, null);
  eq("past the window is stale", Kit.freshness(spec, T0 + 60 * H), { age: "2 days ago", stale: "This snapshot is 2 days old. It is expected every 36h." });
  eq("days window", Kit.freshness({ date: spec.date, stale_after: "2d" }, T0 + 49 * H).stale, "This snapshot is 2 days old. It is expected every 2d.");
  eq("no stale_after, no banner", Kit.freshness({ date: spec.date }, T0 + 500 * H).stale, null);
  eq("seconds old reads just now", Kit.freshness({ date: spec.date }, T0 + 5000).age, "just now");
  eq("date-only has no age", Kit.freshness({ date: "2026-12-09", stale_after: "1h" }, T0 + 500 * H), { age: null, stale: null });
  eq("a future date has no age", Kit.freshness(spec, T0 - H), { age: null, stale: null });
  eq("no clock, no age", Kit.freshness(spec, undefined), { age: null, stale: null });
}

{
  const spec = mk({
    label: "Security review", status: { text: "Needs your decision", tone: "warn" },
    date: "2026-12-01T08:00:00Z", author: "agent", scope: "api", stale_after: "36h",
    _meta: { rev: 5, note: "measured the baseline", published: "2026-12-09T19:07:31Z", compare: { rev: 4, date: "2026-12-08T12:32:00Z" } },
  });
  const { main, Kit } = setup(spec, false);
  eq("spec validates", Kit.validate(spec), []);
  Kit.render();
  eq("no error cards", byClass(main, "error-card").length, 0);
  const head = main.children[0];
  eq("header order", head.children.map((c) => c.className), ["stale", "eyebrow", "", "meta", "rev"]);
  eq("stale is a status", byClass(head, "stale")[0].attrs.role, "status");
  eq("eyebrow", byClass(head, "eyebrow")[0].children.map((c) => c.className), ["label", "status warn"]);
  eq("eyebrow text", byClass(head, "eyebrow")[0].textContent, "Security reviewNeeds your decision");
  eq("age shown", byClass(head, "age").length, 1);
  const meta = head.children.find((c) => c.className === "meta");
  eq("meta has date, author, scope and compared with", /^Dec 1, 2026, .+ · agent · api · .+ ago · compared with Dec 8, /.test(meta.textContent.replace(/UTC/g, "")), true);
  const rev = byClass(head, "rev")[0];
  eq("rev line", /^Rev 5 · Dec 9, .* · “measured the baseline”$/.test(rev.textContent.replace(/ UTC/g, "")), true);
  eq("local and utc spans", [byClass(head, "t-local").length > 0, byClass(head, "t-utc").length > 0], [true, true]);
}

{
  const spec = mk({ label: "L", date: "2026-12-01T08:00:00Z", stale_after: "1h", _meta: { rev: 1 } });
  const { main, Kit } = setup(spec, false);
  Kit.render();
  eq("rev 1 with no note has no revision line", byClass(main, "rev").length, 0);
  eq("no status, label only", byClass(main, "eyebrow")[0].children.map((c) => c.className), ["label"]);
  const p = setup(spec, true);
  p.Kit.render();
  eq("print has no stale banner", byClass(p.main, "stale").length, 0);
  eq("print has no age", byClass(p.main, "age").length, 0);
  eq("print renders only the UTC time", [byClass(p.main, "t-local").length, byClass(p.main, "show").length], [0, 1]);
  eq("print time reads UTC", byClass(p.main, "t-utc")[0].textContent, "Dec 1, 2026, 08:00 UTC");
}

{
  const { main, Kit } = setup(mk({ date: "2026-12-01", stale_after: "1h" }), false);
  Kit.render();
  eq("date-only plus stale_after is a spec problem", byClass(main, "error-card").length, 1);
  eq("date-only shows the date", byClass(main, "meta")[0].textContent, "Dec 1, 2026");
}

process.stdout.write(JSON.stringify(bad));
