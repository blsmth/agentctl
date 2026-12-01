// Behaviour check of kit.js's interactive tables against a tiny stub DOM:
// filters, search and toggles combine with AND, sorting works on the filtered
// rows, the totals row sums visible rows only, and print shows every row.
// Prints a JSON list of failures ([] when all pass). Usage: node table.js <kit.js>
"use strict";
const fs = require("fs");
const vm = require("vm");

class El {
  constructor(tag) { this.tag = tag; this.children = []; this.listeners = {}; this.attrs = {}; this.className = ""; this._text = ""; this.value = ""; this.checked = false; }
  get textContent() { return this._text + this.children.map((c) => c.textContent).join(""); }
  set textContent(v) { this._text = String(v); this.children = []; }
  append(...kids) { for (const k of kids) this.children.push(typeof k === "string" ? Object.assign(new El("#text"), { _text: k }) : k); }
  appendChild(k) { this.append(k); return k; }
  removeChild(k) { this.children = this.children.filter((c) => c !== k); }
  replaceChildren(...kids) { this.children = []; this.append(...kids); }
  prepend(k) { this.children.unshift(k); }
  setAttribute(k, v) { this.attrs[k] = v; }
  removeAttribute(k) { delete this.attrs[k]; }
  hasAttribute(k) { return k in this.attrs; }
  addEventListener(t, f) { (this.listeners[t] = this.listeners[t] || []).push(f); }
  fire(t) { (this.listeners[t] || []).forEach((f) => f()); }
  all(tag) { return this.children.flatMap((c) => (c.tag === tag ? [c] : []).concat(c.all ? c.all(tag) : [])); }
}

function setup(spec, print) {
  const main = new El("main");
  const document = {
    getElementById: (id) => (id === "spec" ? { textContent: JSON.stringify(spec) } : id === "kit-main" ? main : null),
    querySelector: () => main,
    createElement: (t) => new El(t),
    createElementNS: (ns, t) => new El(t),
    createTextNode: (s) => Object.assign(new El("#text"), { _text: s }),
    documentElement: new El("html"),
    body: new El("body"),
    head: new El("head"),
    title: "",
  };
  const window = { document, matchMedia: (q) => ({ matches: q === "print" ? print.on : false, addEventListener() {}, addListener() {} }), location: { search: "" }, addEventListener() {} };
  const sandbox = { window, document, Intl, Promise, getComputedStyle: () => ({ getPropertyValue: () => "" }) };
  vm.createContext(sandbox);
  vm.runInContext(fs.readFileSync(process.argv[2], "utf8"), sandbox);
  return { main, Kit: window.Kit, window };
}

const spec = {
  kind: "comparison", title: "T",
  blocks: [{
    type: "table",
    columns: [
      { key: "name", label: "Name" }, { key: "team", label: "Team" }, { key: "n", label: "N", type: "number" },
      { key: "tags", label: "Tags", type: "tags" }, { key: "old", label: "Old", type: "boolean", hidden: true },
      { key: "draft", label: "Draft", type: "boolean", hidden: true },
    ],
    rows: [
      { name: "alpha", team: "web", n: 5, tags: ["x", "y"], old: true, draft: false },
      { name: "bravo", team: "web", n: 3, tags: ["y"], old: false, draft: false },
      { name: "charlie", team: "api", n: 10, tags: ["x"], old: true, draft: true },
      { name: "Delta", team: "api", n: null, tags: [], old: true, draft: false },
    ],
    filters: ["team", "tags"], search: true,
    toggles: [{ label: "Old", column: "old" }, { label: "Include drafts", column: "draft", default: false, mode: "include" }],
    totals: ["n"],
  }],
};

const bad = [];
function eq(name, got, want) { if (JSON.stringify(got) !== JSON.stringify(want)) bad.push([name, want, got]); }
function names(main) { return main.all("tbody")[0].all("tr").map((tr) => tr.children[0].textContent); }
function total(main) { const f = main.all("tfoot")[0]; return f ? f.all("td").map((td) => td.textContent) : null; }
function controls(main) {
  const bar = main.all("div").find((d) => d.className === "table-controls");
  const labels = bar.all("label");
  return { team: labels[0].all("select")[0], tags: labels[1].all("select")[0], search: labels[2].all("input")[0], old: labels[3].all("input")[0], draft: labels[4].all("input")[0] };
}
function count(main) { return main.all("p").find((p) => /count-note/.test(p.className)).textContent; }

{
  const print = { on: false };
  const { main, Kit } = setup(spec, print);
  Kit.render();
  const c = controls(main);
  eq("default hides drafts", names(main), ["alpha", "bravo", "Delta"]);
  eq("count note", count(main), "Showing 3 of 4");
  eq("totals sum visible", total(main), ["Total", "", "8+", ""]);
  c.draft.checked = true; c.draft.fire("change");
  eq("include drafts", names(main), ["alpha", "bravo", "charlie", "Delta"]);
  eq("totals all", total(main)[2], "18+");
  c.team.value = "api"; c.team.fire("change");
  eq("filter team", names(main), ["charlie", "Delta"]);
  eq("totals follow filter", total(main)[2], "10+");
  c.old.checked = true; c.old.fire("change");
  c.tags.value = "x"; c.tags.fire("change");
  eq("filter+toggle AND", names(main), ["charlie"]);
  c.tags.value = ""; c.tags.fire("change");
  c.search.value = "DELT"; c.search.fire("input");
  eq("search is case-insensitive and ANDed", names(main), ["Delta"]);
  c.search.value = "zzz"; c.search.fire("input");
  eq("empty result", names(main), ["No rows match the current filters."]);
  eq("count when empty", count(main), "Showing 0 of 4");
  eq("no totals when empty", total(main), null);
  c.search.value = ""; c.search.fire("input");
  c.team.value = ""; c.team.fire("change");
  eq("tags element match, then sort", names(main), ["alpha", "charlie", "Delta"]);
  // sort works on filtered rows: click the N header
  const btn = main.all("thead")[0].all("button")[2];
  btn.fire("click");
  eq("sort asc on filtered", names(main), ["alpha", "charlie", "Delta"]);
  btn.fire("click");
  eq("sort desc on filtered", names(main), ["charlie", "alpha", "Delta"]);
  // print shows every row and hides nothing from the totals
  print.on = true;
  c.old.fire("change");
  eq("print shows all rows", names(main).length, 4);
  eq("print totals cover all rows", total(main)[2], "18+");
}

{
  const { main, Kit } = setup({ kind: "comparison", title: "T", blocks: [{ type: "table", columns: [{ key: "a", label: "A" }, { key: "h", label: "H", hidden: true }, { key: "b", label: "B", type: "badges" }, { key: "t", label: "T", type: "tone" }].slice(0, 3), rows: [{ a: "x", h: "secret", b: ["ok", "fail", "meh"] }] }] }, { on: false });
  Kit.render();
  eq("hidden column not rendered", main.all("th").map((th) => th.textContent), ["A", "B"]);
  eq("badge tones", main.all("span").filter((s) => /^badge /.test(s.className)).map((s) => s.className), ["badge good", "badge bad", "badge "]);
  eq("no controls without options", main.all("select").length + main.all("input").length, 0);
}

{
  const { main, Kit } = setup({ kind: "comparison", title: "T", blocks: [{ type: "table", columns: [{ key: "a", label: "A" }, { key: "t", label: "T", hidden: true }], rows: [{ a: "x", t: "warn" }, { a: "y", t: null }], row_tone: "t" }] }, { on: false });
  Kit.render();
  eq("row tone class", main.all("tbody")[0].all("tr").map((tr) => tr.className), ["tone-warn", ""]);
}

{
  const L = (t) => ({ text: t, url: "https://example.com/" + t.replace(/\W+/g, "-") });
  const { main, Kit } = setup({ kind: "comparison", title: "T", blocks: [{ type: "table", columns: [{ key: "mr", label: "MR", type: "link" }, { key: "s", label: "S" }],
    rows: [{ mr: L("b second"), s: "x" }, { mr: L("a first"), s: "x" }, { mr: null, s: "y" }, { mr: L("c third"), s: "y" }], filters: ["mr"], search: true }] }, { on: false });
  Kit.render();
  const bar = main.all("div").find((d) => d.className === "table-controls");
  const labels = bar.all("label");
  const sel = labels[0].all("select")[0], search = labels[1].all("input")[0];
  eq("link filter options are the link texts", sel.all("option").map((o) => o.value), ["", "a first", "b second", "c third"]);
  const first = () => main.all("tbody")[0].all("tr").map((tr) => tr.children[0].textContent);
  sel.value = "b second"; sel.fire("change");
  eq("filter by link text", first(), ["b second"]);
  sel.value = ""; sel.fire("change");
  search.value = "THIRD"; search.fire("input");
  eq("search matches link text", first(), ["c third"]);
  search.value = ""; search.fire("input");
  main.all("thead")[0].all("button")[0].fire("click");
  eq("sort by link text, unknown last", first(), ["a first", "b second", "c third", "unknown"]);
  eq("link cell renders an anchor", main.all("a").length, 3);
}

{
  // badges as strings or {text, tone}; relative dates from the spec date; only/include toggles
  const spec2 = { kind: "comparison", title: "T", date: "2026-11-30T12:00:00Z", blocks: [{ type: "table",
    columns: [{ key: "a", label: "A" }, { key: "b", label: "B", type: "badges" }, { key: "u", label: "U", type: "datetime", relative: true }, { key: "d", label: "D", type: "date", relative: true }, { key: "f", label: "F", type: "boolean", hidden: true }],
    rows: [
      { a: "x", b: ["ok", { text: "lint", tone: "warn" }], u: "2026-11-27T12:00:00Z", d: "2026-11-30", f: true },
      { a: "y", b: [{ text: "ok", tone: "bad" }], u: "2026-11-30T11:59:30Z", d: "2026-09-30", f: false },
      { a: "z", b: null, u: null, d: null, f: true },
    ],
    filters: ["b"], search: true,
    toggles: [{ label: "Flagged", column: "f" }, { label: "Include f", column: "f", mode: "include", default: true }] }] };
  const { main, Kit } = setup(spec2, { on: false });
  Kit.render();
  eq("validates", Kit.validate(spec2), []);
  eq("badge classes", main.all("span").filter((s) => /^badge /.test(s.className)).map((s) => s.className), ["badge good", "badge warn", "badge bad"]);
  const cells = main.all("tbody")[0].all("tr").map((tr) => tr.children.map((c) => c.textContent));
  eq("relative text", cells.map((r) => [r[2], r[3]]), [["3 days", "today"], ["just now", "2 mo"], ["unknown", "unknown"]]);
  const tds = main.all("tbody")[0].all("tr")[0].children;
  eq("absolute date in title", tds[2].title.length > 0, true);
  const bar = main.all("div").find((d) => d.className === "table-controls");
  const labels = bar.all("label");
  const sel = labels[0].all("select")[0], search = labels[1].all("input")[0];
  eq("filter uses badge text", sel.all("option").map((o) => o.value), ["", "lint", "ok"]);
  sel.value = "lint"; sel.fire("change");
  eq("filtered by text", main.all("tbody")[0].all("tr").length, 1);
  sel.value = ""; sel.fire("change");
  search.value = "LINT"; search.fire("input");
  eq("search uses badge text", main.all("tbody")[0].all("tr").length, 1);
  search.value = ""; search.fire("input");
  const flagged = labels[2].all("input")[0], incl = labels[3].all("input")[0];
  incl.checked = false; incl.fire("change");
  eq("include unchecked hides true rows", main.all("tbody")[0].all("tr").map((tr) => tr.children[0].textContent), ["y"]);
  incl.checked = true; incl.fire("change");
  flagged.checked = true; flagged.fire("change");
  eq("only checked shows true rows", main.all("tbody")[0].all("tr").map((tr) => tr.children[0].textContent), ["x", "z"]);
  eq("exclude is rejected", Kit.validateBlock({ type: "table", columns: [{ key: "f", label: "F", type: "boolean" }], rows: [], toggles: [{ label: "x", column: "f", exclude: true }] }).map((e) => e[0]), ["toggles[0].exclude"]);
  {
    const r = (v, spec) => Kit.relativeText(v, Date.parse(spec), Date.parse(spec.slice(0, 10)));
    eq("date-only vs spec calendar day", [r("2026-11-30", "2026-11-30T20:00:00-08:00"), r("2026-11-29", "2026-11-30T20:00:00-08:00"), r("2026-12-01", "2026-11-30T12:00:00Z"), r("2026-12-03", "2026-11-30T12:00:00Z"), r("2025-12-05", "2026-11-30T12:00:00Z")], ["today", "1 day", "in 1 day", "in 3 days", "1 yr"]);
  }
  eq("relative text edge", ["2026-11-30T11:30:00Z", "2026-11-30T09:00:00Z", "2025-11-30T12:00:00Z", "2026-12-02T12:00:00Z"].map((v) => Kit.relativeText(v, Date.parse("2026-11-30T12:00:00Z"))), ["30 min", "3 h", "1 yr", "in 2 days"]);
}

// empty text, badge links, tone_after, the count note and the spark range
{
  const spec = {
    kind: "comparison", title: "T", date: "2026-12-01",
    blocks: [{
      type: "table", title: "T", count: true, filters: ["team"],
      columns: [
        { key: "name", label: "Name" }, { key: "team", label: "Team", empty: "" }, { key: "o", label: "Owner", empty: "-" },
        { key: "tags", label: "Tags", type: "badges", empty: "none" },
        { key: "upd", label: "Updated", type: "date", tone_after: 14 }, { key: "seen", label: "Seen", type: "datetime", tone_after: 1 },
      ],
      rows: [
        { name: "a", team: "x", o: null, tags: [{ text: "ci", tone: "bad", url: "https://e.example/p" }, { text: "plain" }], upd: "2026-11-30", seen: "2026-12-01T07:00:00Z" },
        { name: "b", team: null, o: "me", tags: null, upd: "2026-11-10", seen: "2026-11-29T07:00:00Z" },
      ],
    }],
  };
  const { main, Kit } = setup(spec, { on: false });
  Kit.render();
  eq("polish spec validates", Kit.validate(spec), []);
  const rows = main.all("tbody")[0].all("tr");
  eq("empty text per column", [rows[0].children[2].textContent, rows[1].children[1].textContent, rows[1].children[3].textContent], ["-", "", "none"]);
  eq("default empty stays unknown", Kit.validateBlock({ type: "table", columns: [{ key: "a", label: "A" }], rows: [{ a: null }] }), []);
  const links = main.all("a");
  eq("badge url makes one anchor", links.map((a) => [a.className, a.href, a.target, a.rel]), [["badge bad badge-link", "https://e.example/p", "_blank", "noopener noreferrer"]]);
  eq("tone_after marks only old cells", rows.map((tr) => [tr.children[4].className.includes("stale"), tr.children[5].className.includes("stale")]), [[false, false], [true, true]]);
  eq("count note hidden while nothing narrows", main.all("p").find((p) => /count-note/.test(p.className)).hidden, true);
  const sel = main.all("select")[0];
  sel.value = "x"; sel.fire("change");
  eq("count note shown when narrowed", main.all("p").find((p) => /count-note/.test(p.className)).hidden, false);
  eq("title count when narrowed", main.all("span").find((x) => x.className === "count").textContent, "(1 of 2)");
  sel.value = ""; sel.fire("change");
  eq("title count back to plain", main.all("span").find((x) => x.className === "count").textContent, "(2)");
  eq("badge url must be http", Kit.validateBlock({ type: "table", columns: [{ key: "a", label: "A", type: "badges" }], rows: [{ a: [{ text: "x", url: "ftp://a" }] }] }).map((e) => e[0]), ["rows[0].a[0].url"]);
}
{
  const { main, Kit } = setup({ kind: "comparison", title: "T", blocks: [{ type: "kpis", items: [{ label: "SLO", value: 99.94, format: "percent", spark: [99.9, 99.91, 99.94] }] }] }, { on: false });
  Kit.render();
  eq("spark range uses one precision", main.all("div").find((d) => d.className === "spark-range").textContent, "99.90% to 99.94%");
}

process.stdout.write(JSON.stringify(bad));
