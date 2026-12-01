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
    toggles: [{ label: "Old", column: "old" }, { label: "Include drafts", column: "draft", default: false, exclude: true }],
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

process.stdout.write(JSON.stringify(bad));
