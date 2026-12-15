/* agentctl artifact kit: renders <script type="application/json" id="spec"> into <main>. No dependencies, ES2020. Contract: kit/SPEC.md. */
(function (global) {
  "use strict";

  var doc = global.document;
  var TONES = ["info", "good", "warn", "bad"];
  var BADGE_TONES = ["good", "warn", "bad", "info", "neutral"];
  var TYPES = ["number", "percent", "currency", "duration", "date", "datetime", "text", "status", "link", "boolean", "badges", "tags"];
  var UNKNOWN = "unknown";
  var CHECK_STATUSES = ["done", "todo", "blocked", "skipped", "decided"];
  var CHARTS = ["line", "area", "bar", "stacked_bar", "doughnut", "scatter", "bars"];
  var STACK_NULL = "a stacked area cannot contain null (unknown values would misstate the stack)";
  var LEVELS = ["low", "medium", "high"];
  var SEVERITIES = ["critical", "high", "medium", "low", "info"];
  var TOTAL_TYPES = ["number", "currency", "duration"];

  // ---- pinned CDN libraries (loaded only when a block needs them) ----
  var LIBS = {
    chart: {
      src: "https://cdn.jsdelivr.net/npm/chart.js@4.4.7/dist/chart.umd.min.js",
      integrity: "sha384-vsrfeLOOY6KuIYKDlmVH5UiBmgIdB1oEf7p01YgWHuqmOHfZr374+odEv96n9tNC",
      global: "Chart"
    },
    mermaid: {
      src: "https://cdn.jsdelivr.net/npm/mermaid@11.4.1/dist/mermaid.min.js",
      integrity: "sha384-rbtjAdnIQE/aQJGEgXrVUlMibdfTSa4PQju4HDhN3sR2PmaKFzhEafuePsl9H/9I",
      global: "mermaid"
    }
  };
  var loading = {};
  function loadLib(name) {
    var lib = LIBS[name];
    if (global[lib.global]) return Promise.resolve(global[lib.global]);
    if (!loading[name]) {
      loading[name] = new Promise(function (resolve, reject) {
        var s = doc.createElement("script");
        s.src = lib.src;
        s.integrity = lib.integrity;
        s.crossOrigin = "anonymous";
        s.onload = function () { global[lib.global] ? resolve(global[lib.global]) : reject(new Error(name + " missing")); };
        s.onerror = function () { reject(new Error(name + " failed to load")); };
        doc.head.appendChild(s);
      });
    }
    return loading[name];
  }

  // ---- formatters: every page formats numbers the same way ----
  var NF = new Intl.NumberFormat("en-US", { maximumFractionDigits: 2 });
  var PF = new Intl.NumberFormat("en-US", { maximumFractionDigits: 1 });
  var PFD = [0, 1, 2, 3].map(function (d) { return new Intl.NumberFormat("en-US", { maximumFractionDigits: d }); });
  // Percent text that rounds toward zero, never up, so it never claims a value
  // the data does not reach (99.86 is "99.8%", not "99.9%"). Up to 1 decimal;
  // near 0 and 100 up to 3, with ">99.999" / "<0.001" / ">100" past that. The
  // epsilon keeps float artifacts (34.4999999999 for 34.5) from truncating down.
  function trunc(a, d) { var k = Math.pow(10, d); return Math.floor(a * k + 1e-9) / k; }
  function pct(v) {
    var neg = v < 0, a = Math.abs(v), out;
    var d = a < 0.1 || (a >= 99.9 && a < 100.1) ? 3 : 1;
    if (a > 0 && a < 0.001 - 1e-9) out = "<0.001";
    else if (a < 100 && a > 99.999 + 1e-9) out = ">99.999";
    else if (a > 100 && a < 100.001 - 1e-9) out = ">100";
    else out = PFD[d].format(trunc(a, d));
    if (!neg) return out + "%";
    if (out.charAt(0) === ">") return "<-" + out.slice(1) + "%";
    if (out.charAt(0) === "<") return ">-" + out.slice(1) + "%";
    return "-" + out + "%";
  }
  // a chart unit that starts with "%" is a percent; the rest follows the number
  function pctUnit(u) { return typeof u === "string" && u.charAt(0) === "%"; }
  var DF = new Intl.DateTimeFormat("en-US", { year: "numeric", month: "short", day: "numeric", timeZone: "UTC" });
  function isNil(v) { return v === null || v === undefined || v === ""; }
  function isNum(v) { return typeof v === "number" && isFinite(v); }
  function pad2(n) { return n < 10 ? "0" + n : String(n); }

  var fmt = {
    unknown: UNKNOWN,
    number: function (v) { return isNil(v) ? UNKNOWN : isNum(v) ? NF.format(v) : String(v); },
    percent: function (v) { return isNil(v) ? UNKNOWN : isNum(v) ? pct(v) : String(v); },
    // whole: every currency value in the caller's group is a whole number, so no decimals ($750, not $750.00)
    currency: function (v, code, whole) {
      if (isNil(v)) return UNKNOWN;
      if (!isNum(v)) return String(v);
      var d = whole === true || Math.abs(v) >= 1000 ? 0 : 2;
      try {
        return new Intl.NumberFormat("en-US", { style: "currency", currency: code || "USD", minimumFractionDigits: d, maximumFractionDigits: d }).format(v);
      } catch (e) { return NF.format(v) + " " + code; }
    },
    // value is in seconds
    duration: function (v) {
      if (isNil(v)) return UNKNOWN;
      if (!isNum(v)) return String(v);
      var sign = v < 0 ? "-" : "", s = Math.abs(v);
      // never round up into the next unit: 999.6 ms is not "1000 ms", 59.97 s is not "60 s"
      if (s < 1) return sign + Math.min(Math.round(s * 1000), 999) + " ms";
      if (s < 60) return sign + (PF.format(s) === "60" ? "59.9" : PF.format(s)) + " s";
      var t = Math.floor(s), d = Math.floor(t / 86400), hr = Math.floor((t % 86400) / 3600), m = Math.floor((t % 3600) / 60), sec = t % 60;
      if (t < 3600) return sign + m + "m " + pad2(sec) + "s";
      if (t < 86400) return sign + hr + "h " + pad2(m) + "m";
      return sign + d + "d " + hr + "h";
    },
    // ISO "YYYY-MM-DD" or a full ISO timestamp; anything else is shown as given
    date: function (v) {
      if (isNil(v)) return UNKNOWN;
      var s = String(v);
      if (!/^\d{4}-\d{2}-\d{2}(T.*)?$/.test(s)) return s;
      var t = Date.parse(s.length === 10 ? s + "T00:00:00Z" : s);
      return isNaN(t) ? s : DF.format(new Date(t));
    },
    // RFC 3339 timestamp, shown in the viewer's local time as "YYYY-MM-DD HH:MM"
    datetime: function (v) {
      if (isNil(v)) return UNKNOWN;
      var t = Date.parse(String(v));
      if (isNaN(t)) return String(v);
      var d = new Date(t);
      return d.getFullYear() + "-" + pad2(d.getMonth() + 1) + "-" + pad2(d.getDate()) + " " + pad2(d.getHours()) + ":" + pad2(d.getMinutes());
    },
    text: function (v) { return isNil(v) ? UNKNOWN : String(v); },
    status: function (v) { return isNil(v) ? UNKNOWN : String(v); },
    boolean: function (v) { return typeof v === "boolean" ? (v ? "Yes" : "No") : isNil(v) ? UNKNOWN : String(v); },
    // chart value with its unit: a unit starting with "%" is a percent ("99.8% uptime")
    withUnit: function (v, u) { return pctUnit(u) ? pct(v) + u.slice(1) : NF.format(v) + (u ? " " + u : ""); },
    by: function (type, v, code, whole) {
      var f = fmt[type] || fmt.text;
      return f(v, code, whole);
    },
    // true when every non-null number in values is a whole number (and there is at least one)
    allWhole: function (values) {
      var n = 0;
      for (var i = 0; i < values.length; i++) {
        var v = values[i];
        if (!isNum(v)) continue;
        if (Math.floor(v) !== v) return false;
        n++;
      }
      return n > 0;
    },
    signed: function (type, v, code, whole) {
      var out = fmt.by(type, v, code, whole);
      if (!isNum(v) || v <= 0) return out;
      return out.charAt(0) === ">" || out.charAt(0) === "<" ? out.charAt(0) + "+" + out.slice(1) : "+" + out;
    }
  };

  var STATUS_TONES = {
    good: ["fixed", "resolved", "closed", "mitigated", "ok", "pass", "passed", "passing", "healthy", "good", "done", "success", "succeeded", "green", "up"],
    warn: ["warn", "warning", "degraded", "pending", "slow", "partial", "yellow", "running"],
    bad: ["fail", "failed", "failing", "error", "down", "blocked", "bad", "red", "critical"]
  };
  function statusTone(v) {
    var s = String(v).toLowerCase();
    for (var t in STATUS_TONES) if (STATUS_TONES[t].indexOf(s) >= 0) return t;
    return "";
  }

  // ---- schema: closed set of block types, flat fields ----
  var HEADERS = ["standard", "compact", "masthead", "band", "memo"];
  var PLACES = ["top", "inline", "end"];
  var S = function (o) { return o; };
  var HERO_VARIANTS = ["stat", "statement", "figure"];
  var SCHEMA = {
    // one thing that leads the page; which fields apply depends on variant (POST.hero); no title, collapsed, tab or count
    hero: {
      variant: S({ t: "enum", req: 1, v: HERO_VARIANTS }),
      label: S({ t: "str" }),
      items: S({ t: "arr", of: {
        label: { t: "str" }, value: { t: "strnum", req: 1, nul: 1 }, unit: { t: "str", max: 12 },
        format: { t: "enum", v: ["number", "percent", "currency", "duration", "text"] }, currency: { t: "cur" },
        delta: { t: "strnum" }, trend: { t: "enum", v: ["good", "bad", "neutral"] }, better: { t: "enum", v: ["lower", "higher"] }, tone: { t: "enum", v: TONES },
        spark: { t: "nums" } } }),
      note: S({ t: "str", inl: 1 }),
      size: S({ t: "enum", v: ["lg", "md"] }),
      text: S({ t: "str", inl: 1 }),
      src: S({ t: "imgsrc" }), alt: S({ t: "str" }), caption: S({ t: "str" })
    },
    summary: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: {
        tone: { t: "enum", v: TONES }, title: { t: "str" }, text: { t: "str", req: 1, inl: 1 } } })
    },
    decisions: {
      title: S({ t: "str" }),
      place: S({ t: "enum", v: PLACES }),
      items: S({ t: "arr", req: 1, of: {
        text: { t: "str", req: 1, inl: 1 }, detail: { t: "str", inl: 1 }, owner: { t: "str" }, due: { t: "isodate" },
        options: { t: "strs" }, recommended: { t: "str" }, status: { t: "enum", v: ["open", "decided"] }, answer: { t: "str" } } })
    },
    list: {
      title: S({ t: "str" }),
      limit: S({ t: "posint" }),
      items: S({ t: "arr", req: 1, empty: 1, of: { text: { t: "str", req: 1, inl: 1 }, note: { t: "str", inl: 1 }, tone: { t: "enum", v: TONES }, group: { t: "str" } } }),
      empty: S({ t: "str" })
    },
    kpis: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: {
        label: { t: "str", req: 1 }, value: { t: "strnum", req: 1, nul: 1 }, url: { t: "url" },
        format: { t: "enum", v: ["number", "percent", "currency", "duration", "text"] }, currency: { t: "cur" },
        delta: { t: "strnum" }, trend: { t: "enum", v: ["good", "bad", "neutral"] }, better: { t: "enum", v: ["lower", "higher"] }, tone: { t: "enum", v: TONES }, note: { t: "str" },
        spark: { t: "nums" },
        breakdown: { t: "arr", of: { label: { t: "str", req: 1 }, value: { t: "strnum", req: 1, nul: 1 } } } } })
    },
    before_after: {
      title: S({ t: "str" }), before_label: S({ t: "str" }), after_label: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: {
        label: { t: "str", req: 1 }, before: { t: "strnum", req: 1, nul: 1 }, after: { t: "strnum", req: 1, nul: 1 },
        format: { t: "enum", v: ["number", "percent", "currency", "duration", "text"] }, currency: { t: "cur" },
        better: { t: "enum", v: ["lower", "higher"] }, note: { t: "str" } } })
    },
    progress: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: {
        label: { t: "str", req: 1 }, value: { t: "num", req: 1 }, max: { t: "num" },
        format: { t: "enum", v: ["number", "currency", "duration"] }, currency: { t: "cur" },
        tone: { t: "enum", v: TONES }, note: { t: "str" } } })
    },
    chart: {
      title: S({ t: "str" }),
      chart: S({ t: "enum", req: 1, v: CHARTS }),
      labels: S({ t: "strs" }),
      series: S({ t: "arr", req: 1, of: { name: { t: "str", req: 1 }, values: { t: "nums", req: 1 }, x: { t: "nums" } } }),
      unit: S({ t: "str" }), x_label: S({ t: "str" }), y_label: S({ t: "str" }), note: S({ t: "str" }),
      excluded: S({ t: "strs" }),
      horizontal: S({ t: "bool" }), x_axis: S({ t: "enum", v: ["date"] }),
      values: S({ t: "bool" }),
      format: S({ t: "enum", v: ["number", "currency", "percent", "duration"] }), currency: S({ t: "cur" })
    },
    table: {
      title: S({ t: "str" }),
      columns: S({ t: "arr", req: 1, of: {
        key: { t: "str", req: 1 }, label: { t: "str", req: 1 }, type: { t: "enum", v: TYPES }, currency: { t: "cur" }, hidden: { t: "bool" }, relative: { t: "bool" }, empty: { t: "str" }, tone_after: { t: "num" }, primary: { t: "bool" } } }),
      rows: S({ t: "rows", req: 1 }),
      layout: S({ t: "enum", v: ["auto", "table", "cards"] }),
      totals: S({ t: "strs" }), totals_label: S({ t: "str" }),
      sortable: S({ t: "bool" }), sort_by: S({ t: "str" }), sort_dir: S({ t: "enum", v: ["asc", "desc"] }), note: S({ t: "str" }),
      filters: S({ t: "strs" }), search: S({ t: "bool" }),
      toggles: S({ t: "arr", of: { label: { t: "str", req: 1 }, column: { t: "str", req: 1 }, "default": { t: "bool" }, mode: { t: "enum", v: ["only", "include"] } } }),
      row_tone: S({ t: "str" }), row_key: S({ t: "str" })
    },
    text: { title: S({ t: "str" }), text: S({ t: "str", req: 1, inl: 1 }) },
    note: { title: S({ t: "str" }), text: S({ t: "str", req: 1, inl: 1 }), tone: S({ t: "enum", v: TONES }) },
    mermaid: { title: S({ t: "str" }), source: S({ t: "str", req: 1 }), caption: S({ t: "str" }), width: S({ t: "enum", v: ["normal", "breakout"] }) },
    comparison: {
      title: S({ t: "str" }),
      options: S({ t: "arr", req: 1, of: {
        name: { t: "str", req: 1 }, description: { t: "str" }, pros: { t: "strs" }, cons: { t: "strs" },
        effort: { t: "str" }, recommended: { t: "bool" } } }),
      criteria: S({ t: "arr", of: { label: { t: "str", req: 1, max: 40 }, values: { t: "cells", req: 1 } } }),
      recommendation: S({ t: "str", inl: 1 })
    },
    timeline: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: {
        date: { t: "str", req: 1 }, title: { t: "str", req: 1 }, text: { t: "str", inl: 1 }, tone: { t: "enum", v: TONES },
        phase: { t: "str", max: 40 }, state: { t: "enum", v: ["done", "now", "planned"] } } })
    },
    image: {
      title: S({ t: "str" }),
      src: S({ t: "imgsrc" }), alt: S({ t: "str" }),
      images: S({ t: "arr", of: { src: { t: "imgsrc", req: 1 }, alt: { t: "str", req: 1 }, caption: { t: "str" } } }),
      caption: S({ t: "str" }), width: S({ t: "enum", v: ["full", "wide", "narrow", "breakout"] })
    },
    code: {
      title: S({ t: "str" }),
      code: S({ t: "str", req: 1 }), language: S({ t: "str" }), caption: S({ t: "str" }), line_numbers: S({ t: "bool" })
    },
    steps: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: { title: { t: "str", req: 1 }, text: { t: "str", inl: 1 }, code: { t: "str" }, language: { t: "str" } } })
    },
    checklist: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: {
        text: { t: "str", req: 1, inl: 1 }, status: { t: "enum", v: CHECK_STATUSES }, owner: { t: "str" }, due: { t: "isodate" } } })
    },
    findings: {
      title: S({ t: "str" }),
      limit: S({ t: "posint" }),
      items: S({ t: "arr", req: 1, of: {
        title: { t: "str", req: 1 }, severity: { t: "enum", req: 1, v: SEVERITIES },
        detail: { t: "str", inl: 1 }, fix: { t: "str", inl: 1 }, ref: { t: "str", inl: 1 }, status: { t: "str" } } })
    },
    risks: {
      title: S({ t: "str" }),
      sort: S({ t: "enum", v: ["severity", "none"] }),
      items: S({ t: "arr", req: 1, of: {
        risk: { t: "str", req: 1 }, likelihood: { t: "enum", req: 1, v: LEVELS }, impact: { t: "enum", req: 1, v: LEVELS },
        owner: { t: "str" }, mitigation: { t: "str" }, status: { t: "str" } } })
    },
    facts: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: { label: { t: "str", req: 1 }, value: { t: "strnum", req: 1, nul: 1 } } })
    },
    quote: { title: S({ t: "str" }), text: S({ t: "str", req: 1 }), attribution: S({ t: "str" }), size: S({ t: "enum", v: ["normal", "pull"] }) },
    html: { title: S({ t: "str" }), html: S({ t: "str", req: 1 }) },
    // a heading that groups the blocks after it: none of the layout fields below
    section: { title: S({ t: "str", req: 1 }), text: S({ t: "str", inl: 1 }), numbered: S({ t: "bool" }) },
    sources: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: { label: { t: "str", req: 1 }, url: { t: "url" }, note: { t: "str" } } })
    }
  };
  // accepted on every block: span sits it beside a neighbour, collapsed folds it under its title
  // tab puts it in a tab strip with its neighbouring tabbed blocks; count shows "(N)" after the title
  var SPANS = ["full", "half", "third", "two_thirds"];
  var COMMON = { span: { t: "enum", v: SPANS }, collapsed: { t: "bool" }, tab: { t: "str" } };
  var COUNTED = ["list", "summary", "checklist", "table", "findings"];
  var SECTION_NO = ["span", "collapsed", "tab", "count", "emphasis"];
  Object.keys(SCHEMA).forEach(function (k) {
    SCHEMA[k].break_before = { t: "bool" }; // every block, a section included: starts a new page in print
    if (k === "hero") { SCHEMA[k].span = COMMON.span; return; } // a hero takes span and break_before only
    if (k === "decisions" || k === "section") return; // decisions is hoisted, a section is a heading: no span, collapsed or tab
    Object.keys(COMMON).forEach(function (f) { SCHEMA[k][f] = COMMON[f]; });
    if (COUNTED.indexOf(k) >= 0) SCHEMA[k].count = { t: "bool" };
    if (k !== "sources") SCHEMA[k].emphasis = { t: "enum", v: ["strong", "quiet"] }; // not on decisions, section, hero (returned above) or sources
  });
  var ROWSPAN = ["half", "third", "two_thirds"];
  var ACCENTS = ["blue", "teal", "violet", "orange", "pink", "slate"];
  var STYLES = ["quiet", "editorial", "technical", "poster", "memo"];
  var SHAPES = ["briefing", "story", "scorecard", "comparison", "board", "timeline", "gallery"];
  var KIND_SHAPE = { report: "briefing", dashboard: "board", comparison: "comparison", diagram: "gallery" };
  // The page shape: the declared shape, else the older kind's alias, else "".
  function resolveShape(spec) {
    if (!isObj(spec)) return "";
    if (SHAPES.indexOf(spec.shape) >= 0) return spec.shape;
    return Object.prototype.hasOwnProperty.call(KIND_SHAPE, spec.kind) ? KIND_SHAPE[spec.kind] : "";
  }
  // Defaults a shape picks when the author has not set the field. width: "" is the kit's own; toc: whether
  // toc:auto shows a contents list; num: sections are numbered unless numbered:false; src: "yes", "no" or
  // "stat" (the sources notice shows only when the page has a stat block). A page that declares only the
  // older kind keeps what that kind always did, so earlier specs render the same.
  var SHAPE_DEFAULTS = {
    briefing: { width: "", toc: true, num: true, src: "yes" },
    story: { width: "prose", toc: false, num: false, src: "stat" },
    scorecard: { width: "", toc: false, num: false, src: "yes" },
    comparison: { width: "wide", toc: false, num: true, src: "yes" },
    board: { width: "", toc: false, num: true, src: "yes" },
    timeline: { width: "", toc: false, num: false, src: "stat" },
    gallery: { width: "wide", toc: false, num: false, src: "no" }
  };
  var KIND_DEFAULTS = {
    briefing: SHAPE_DEFAULTS.briefing, board: SHAPE_DEFAULTS.board,
    comparison: { width: "", toc: true, num: true, src: "no" }, gallery: { width: "", toc: true, num: true, src: "no" }
  };
  function shapeDefaults(spec) {
    var shape = resolveShape(spec);
    if (!shape) return KIND_DEFAULTS.briefing;
    return SHAPES.indexOf(spec.shape) >= 0 ? SHAPE_DEFAULTS[shape] : KIND_DEFAULTS[shape];
  }
  // Where the decisions box sits when the block does not say. Only an explicit shape picks a default; a spec with just
  // the older kind keeps the box at the top, as it always did.
  var SHAPE_PLACE = { briefing: "top", board: "top", scorecard: "inline", comparison: "inline", story: "end", timeline: "end", gallery: "end" };
  function decisionsPlace(spec, b) {
    if (isObj(b) && PLACES.indexOf(b.place) >= 0) return b.place;
    return isObj(spec) && SHAPES.indexOf(spec.shape) >= 0 ? SHAPE_PLACE[spec.shape] : "top";
  }
  var STYLE_HEADER = { quiet: "standard", technical: "compact", editorial: "masthead", poster: "band", memo: "memo" };
  // The header variant: theme.header, else the style's own (quiet when there is none).
  function headerVariant(spec) {
    var t = isObj(spec) && isObj(spec.theme) ? spec.theme : {};
    if (HEADERS.indexOf(t.header) >= 0) return t.header;
    return STYLE_HEADER[STYLES.indexOf(t.style) >= 0 ? t.style : "quiet"];
  }
  var STAT_BLOCKS = ["kpis", "chart", "before_after", "progress"];
  var TOP = {
    shape: { t: "enum", v: SHAPES },
    kind: { t: "enum", v: ["report", "dashboard", "comparison", "diagram"] }, // the older name for shape
    title: { t: "str", req: 1 }, summary: { t: "str" }, date: { t: "isodate" }, author: { t: "str" }, scope: { t: "str" }, to: { t: "str", max: 80 },
    brand: { t: "str" }, client: { t: "str" },
    label: { t: "str", max: 40 },
    status: { t: "obj", of: { text: { t: "str", req: 1, max: 40 }, tone: { t: "enum", v: BADGE_TONES } } },
    stale_after: { t: "stale" },
    compare: { t: "enum", v: ["previous"] },
    toc: { t: "enum", v: ["auto", "on", "off"] },
    theme: { t: "obj", of: {
      style: { t: "enum", v: STYLES },
      accent: { t: "enum", v: ACCENTS },
      density: { t: "enum", v: ["comfortable", "compact"] },
      width: { t: "enum", v: ["prose", "standard", "wide"] },
      header: { t: "enum", v: HEADERS } } },
    // reserved: only `agentctl artifact render` writes it
    _meta: { t: "obj", of: {
      rev: { t: "posint" }, note: { t: "str" }, published: { t: "datetime" },
      compare: { t: "obj", of: { rev: { t: "posint" }, date: { t: "isodate" } } },
      sparks: { t: "strs" },
      tables: { t: "map", of: { "new": { t: "strs" }, changed: { t: "strs" }, gone: { t: "num" } } } } },
    blocks: { t: "arr", req: 1 }
  };

  var STALE_RE = /^[1-9]\d*(h|d)$/;
  function isObj(v) { return v !== null && typeof v === "object" && !Array.isArray(v); }

  // ISO calendar date "YYYY-MM-DD" (a real day) or an RFC 3339 timestamp with seconds and an offset
  function validDay(y, m, d) {
    var t = new Date(Date.UTC(y, m - 1, d));
    return t.getUTCFullYear() === y && t.getUTCMonth() === m - 1 && t.getUTCDate() === d;
  }
  function isDateOnly(s) {
    var m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s);
    return !!m && validDay(+m[1], +m[2], +m[3]);
  }
  function isDateTime(s) {
    var m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(\.\d+)?(Z|[+-](\d{2}):(\d{2}))$/.exec(s);
    return !!m && validDay(+m[1], +m[2], +m[3]) && +m[4] < 24 && +m[5] < 60 && +m[6] < 60 && (!m[9] || (+m[9] < 24 && +m[10] < 60));
  }

  // Shape of an image src; `agentctl artifact render` has already inlined local files as data: URIs.
  function imgSrcProblem(s) {
    if (s.trim() === "") return "must not be empty";
    if (/^https:\/\//.test(s) || /^data:image\/(png|jpeg|gif|webp);base64,/.test(s)) return "";
    if (/^http:\/\//i.test(s)) return "http: images are blocked by the page's CSP; use https:// or a local file";
    if (/^[A-Za-z][A-Za-z0-9+.-]*:/.test(s)) return "unsupported scheme in " + JSON.stringify(s) + " (use a local file path or an https:// URL)";
    return "";
  }

  // ---- inline subset: **bold**, `code`, [label](url) ----
  // Scanned left to right per line, no nesting: inside a code span or bold run the text is literal and an
  // unclosed marker is literal text. The Go validator (internal/artifactkit/inline.go) scans the same way.
  // The label has no brackets or newline; the url runs to the first ")" and has no space (ASCII-only classes).
  var LINK = /\[([^\[\]\n]+)\]\(([^) \t\r\n]*)\)/y;
  function isHttp(u) { return /^https?:\/\//.test(u); }
  // tokens: {t:"text"|"b"|"code"|"a", s, href}
  function inlineTokens(line) {
    var out = [], lit = "", i = 0, j;
    function flush() { if (lit) { out.push({ t: "text", s: lit }); lit = ""; } }
    while (i < line.length) {
      var c = line.charAt(i);
      if (c === "`" && (j = line.indexOf("`", i + 1)) > i + 1) {
        flush(); out.push({ t: "code", s: line.slice(i + 1, j) }); i = j + 1; continue;
      }
      if (c === "*" && line.charAt(i + 1) === "*" && (j = line.indexOf("**", i + 2)) > i + 2) {
        flush(); out.push({ t: "b", s: line.slice(i + 2, j) }); i = j + 2; continue;
      }
      if (c === "[") {
        LINK.lastIndex = i;
        var m = LINK.exec(line);
        if (m) { flush(); out.push({ t: "a", s: m[1], href: m[2] }); i += m[0].length; continue; }
      }
      lit += c; i++;
    }
    flush();
    return out;
  }
  // the one check behind inline links and link table cells
  function linkProblem(u) { return isHttp(u) ? "" : "link " + JSON.stringify(u) + " must be an http(s) URL"; }
  function inlineProblem(str) {
    var lines = str.split("\n");
    for (var a = 0; a < lines.length; a++) {
      var toks = inlineTokens(lines[a]);
      for (var b = 0; b < toks.length; b++) if (toks[b].t === "a" && linkProblem(toks[b].href)) return linkProblem(toks[b].href);
    }
    return "";
  }

  // the shape of a {text, url} table cell; whether the column is a link column is the table rule's concern
  function linkCellShape(c, path, errs) {
    Object.keys(c).sort().forEach(function (k) {
      if (k !== "text" && k !== "url") errs.push([path + "." + k, "unknown field (a link cell has only text and url)"]);
    });
    if (typeof c.text !== "string" || c.text.trim() === "") errs.push([path + ".text", "required non-empty string"]);
    if (typeof c.url !== "string") errs.push([path + ".url", "required http(s) URL"]);
    else if (linkProblem(c.url)) errs.push([path + ".url", linkProblem(c.url)]);
  }

  function check(val, s, path, errs) {
    if (val === undefined) { if (s.req) errs.push([path, "required"]); return; }
    if (val === null) {
      if (s.nul) return;
      errs.push([path, s.req ? "required" : "null is not allowed; omit the field"]);
      return;
    }
    var i;
    switch (s.t) {
      case "str":
        if (typeof val !== "string") errs.push([path, "expected a string"]);
        else if (s.req && val.trim() === "") errs.push([path, "must not be empty"]);
        else if (s.max && Array.from(val).length > s.max) errs.push([path, "must be at most " + s.max + " characters (got " + Array.from(val).length + ")"]);
        else if (s.inl) { var ip0 = inlineProblem(val); if (ip0) errs.push([path, ip0]); }
        break;
      case "num": if (!isNum(val)) errs.push([path, "expected a number"]); break;
      case "strnum": if (typeof val !== "string" && !isNum(val)) errs.push([path, "expected a string or number"]); break;
      case "bool": if (typeof val !== "boolean") errs.push([path, "expected true or false"]); break;
      case "enum":
        if (s.v.indexOf(val) < 0) errs.push([path, "expected one of " + s.v.join(", ") + " (got " + JSON.stringify(val) + ")"]);
        break;
      case "isodate":
        if (typeof val !== "string") errs.push([path, "expected a string"]);
        else if (!isDateOnly(val) && !isDateTime(val)) errs.push([path, "expected an ISO date YYYY-MM-DD or an RFC 3339 datetime (got " + JSON.stringify(val) + ")"]);
        break;
      case "datetime": if (typeof val !== "string" || !isDateTime(val)) errs.push([path, "expected an RFC 3339 datetime such as 2026-11-24T09:30:00Z"]); break;
      case "posint": if (!isNum(val) || val < 1 || Math.floor(val) !== val) errs.push([path, "expected a positive integer"]); break;
      case "stale": if (typeof val !== "string" || !STALE_RE.test(val)) errs.push([path, "expected a number of hours or days such as 36h or 7d"]); break;
      case "obj": checkObj(val, s.of, path, errs); break;
      case "map":
        if (!isObj(val)) { errs.push([path, "expected an object"]); break; }
        Object.keys(val).sort().forEach(function (k) { checkObj(val[k], s.of, path + "." + k, errs); });
        break;
      case "cur": if (typeof val !== "string" || !/^[A-Z]{3}$/.test(val)) errs.push([path, "expected a 3-letter ISO currency code such as USD"]); break;
      case "url": if (typeof val !== "string" || !/^https?:\/\//.test(val)) errs.push([path, "expected an http(s) URL"]); break;
      case "imgsrc":
        if (typeof val !== "string") errs.push([path, "expected a string"]);
        else { var ip = imgSrcProblem(val); if (ip) errs.push([path, ip]); }
        break;
      case "strs":
        if (!Array.isArray(val)) errs.push([path, "expected an array of strings"]);
        else val.forEach(function (x, j) { if (typeof x !== "string") errs.push([path + "[" + j + "]", "expected a string"]); });
        break;
      case "nums":
        if (!Array.isArray(val)) errs.push([path, "expected an array of numbers (null for unknown)"]);
        else val.forEach(function (x, j) { if (x !== null && !isNum(x)) errs.push([path + "[" + j + "]", "expected a number or null"]); });
        break;
      case "rows":
        if (!Array.isArray(val)) { errs.push([path, "expected an array of row objects"]); break; }
        val.forEach(function (r, j) {
          if (!isObj(r)) { errs.push([path + "[" + j + "]", "expected an object keyed by column key"]); return; }
          Object.keys(r).forEach(function (k) {
            var x = r[k];
            var cp = path + "[" + j + "]." + k;
            if (isObj(x)) { linkCellShape(x, cp, errs); return; }
            if (Array.isArray(x)) { x.forEach(function (e, n) {
              if (isObj(e)) badgeShape(e, cp + "[" + n + "]", errs);
              else if (typeof e !== "string") errs.push([cp + "[" + n + "]", "expected a string or a {text, tone} badge"]);
            }); return; }
            if (x !== null && typeof x !== "string" && !isNum(x) && typeof x !== "boolean") errs.push([cp, "expected a string, number, boolean, array of strings, null or a {text, url} link"]);
          });
        });
        break;
      case "cells":
        if (!Array.isArray(val)) { errs.push([path, "expected an array of cells (a string, null or a {text, lead, tone} object)"]); break; }
        val.forEach(function (x, j) {
          var cp = path + "[" + j + "]";
          if (x === null) return;
          if (typeof x === "string") { var cpr = inlineProblem(x); if (cpr) errs.push([cp, cpr]); }
          else if (isObj(x)) checkObj(x, { text: { t: "str", req: 1, inl: 1 }, lead: { t: "str", max: 40 }, tone: { t: "enum", v: ["good", "warn", "bad"] } }, cp, errs);
          else errs.push([cp, "expected a string, null or a {text, lead, tone} object"]);
        });
        break;
      case "arr":
        if (!Array.isArray(val)) { errs.push([path, "expected an array"]); break; }
        if (s.req && !s.empty && val.length === 0) errs.push([path, "must not be empty"]);
        if (s.of) for (i = 0; i < val.length; i++) checkObj(val[i], s.of, path + "[" + i + "]", errs);
        break;
    }
  }
  function checkObj(obj, schema, path, errs) {
    if (!isObj(obj)) { errs.push([path, "expected an object"]); return; }
    Object.keys(obj).forEach(function (k) {
      if (!Object.prototype.hasOwnProperty.call(schema, k)) {
        var msg = k === "exclude" && schema.mode ? "unknown field: exclude was replaced by mode (\"only\" or \"include\"); exclude: true is mode: \"include\"" : "unknown field";
        errs.push([path ? path + "." + k : k, msg]);
      }
    });
    Object.keys(schema).forEach(function (k) { check(obj[k], schema[k], path ? path + "." + k : k, errs); });
  }

  // shape of a {text, tone} badges element; whether the column is a badges column is the table rule's concern
  function badgeShape(e, path, errs) {
    Object.keys(e).forEach(function (k) { if (k !== "text" && k !== "tone" && k !== "url") errs.push([path + "." + k, "unknown field (a badge has only text, tone and url)"]); });
    if (typeof e.text !== "string" || e.text.trim() === "") errs.push([path + ".text", "required non-empty string"]);
    if (e.tone !== undefined && BADGE_TONES.indexOf(e.tone) < 0)
      errs.push([path + ".tone", "expected one of " + BADGE_TONES.join(", ") + " (got " + JSON.stringify(e.tone) + ")"]);
    if (e.url !== undefined) {
      if (typeof e.url !== "string") errs.push([path + ".url", "expected an http(s) URL"]);
      else if (linkProblem(e.url)) errs.push([path + ".url", linkProblem(e.url)]);
    }
  }

  // cross-field rules that the per-field schema cannot express
  var HERO_FIELDS = { stat: ["label", "items", "note", "size"], statement: ["label", "text"], figure: ["src", "alt", "caption"] };
  var POST = {
    hero: function (b, errs) {
      var own = HERO_FIELDS[b.variant];
      Object.keys(b).forEach(function (k) {
        if (k === "type" || k === "variant" || k === "span" || k === "break_before" || own.indexOf(k) >= 0) return;
        errs.push([k, "not allowed on a " + b.variant + " hero (it takes " + own.join(", ") + ")"]);
      });
      if (errs.length) return;
      function need(k) { if (typeof b[k] !== "string" || b[k].trim() === "") errs.push([k, "required on a " + b.variant + " hero"]); }
      if (b.variant === "statement") need("text");
      else if (b.variant === "figure") { need("src"); need("alt"); }
      else {
        var n = Array.isArray(b.items) ? b.items.length : 0;
        if (n < 1 || n > 3) { errs.push(["items", "a stat hero needs 1 to 3 items (got " + n + ")"]); return; }
        b.items.forEach(function (it, i) {
          var p = "items[" + i + "].";
          if (n > 1 && (typeof it.label !== "string" || it.label.trim() === "")) errs.push([p + "label", "required when a hero has more than one item"]);
          if (n > 1 && it.spark !== undefined) errs.push([p + "spark", "a trend line goes with a single stat; drop spark or use one item"]);
        });
      }
    },
    decisions: function (b, errs) {
      b.items.forEach(function (it, i) {
        var p = "items[" + i + "].";
        if (it.options !== undefined) {
          if (it.options.length < 2 || it.options.length > 4) errs.push([p + "options", "needs 2 to 4 options (got " + it.options.length + ")"]);
          var seen = {};
          it.options.forEach(function (o, j) {
            var n = Array.from(o).length;
            if (o.trim() === "") errs.push([p + "options[" + j + "]", "must not be empty"]);
            else if (n > 24) errs.push([p + "options[" + j + "]", "must be at most 24 characters (got " + n + ")"]);
            else if (seen[o]) errs.push([p + "options[" + j + "]", "duplicate option " + JSON.stringify(o)]);
            seen[o] = true;
          });
        }
        if (it.recommended !== undefined && (!it.options || it.options.indexOf(it.recommended) < 0))
          errs.push([p + "recommended", "must be one of options"]);
        var decided = it.status === "decided";
        if (decided && (typeof it.answer !== "string" || it.answer.trim() === "")) errs.push([p + "answer", "required when status is decided"]);
        else if (!decided && it.answer !== undefined) errs.push([p + "answer", "only a decided item has an answer (set status: decided)"]);
        else if (it.answer !== undefined && it.answer.trim() === "") errs.push([p + "answer", "must not be empty"]);
      });
    },
    chart: function (b, errs) {
      if (!Array.isArray(b.series)) return;
      var scatter = b.chart === "scatter", hasLabels = Array.isArray(b.labels), labels = hasLabels ? b.labels : [];
      if (scatter && hasLabels) errs.push(["labels", "a scatter chart does not use labels; give each series an x array"]);
      else if (!scatter && !hasLabels) errs.push(["labels", "required"]);
      b.series.forEach(function (s, i) {
        if (!isObj(s) || !Array.isArray(s.values)) return;
        var hasX = Array.isArray(s.x), p = "series[" + i + "].x";
        if (scatter) {
          if (!hasX) { errs.push([p, "required for a scatter chart"]); return; }
          if (s.x.length !== s.values.length) errs.push([p, "has " + s.x.length + " values but values has " + s.values.length]);
          s.x.forEach(function (x, j) { if (x === null) errs.push([p + "[" + j + "]", "expected a number, not null"]); });
        } else if (hasX) errs.push([p, "only a scatter chart takes x"]);
        else if (s.values.length !== labels.length)
          errs.push(["series[" + i + "].values", "has " + s.values.length + " values but labels has " + labels.length]);
      });
      if (b.chart !== "bars") ["format", "currency"].forEach(function (k) {
        if (Object.prototype.hasOwnProperty.call(b, k)) errs.push([k, "only a bars chart takes " + k]);
      });
      if (["bar", "stacked_bar", "doughnut"].indexOf(b.chart) < 0 && Object.prototype.hasOwnProperty.call(b, "values"))
        errs.push(["values", "a " + b.chart + " chart does not support this field"]);
      if (b.chart === "bars") {
        ["horizontal", "x_axis", "x_label", "y_label"].forEach(function (k) {
          if (Object.prototype.hasOwnProperty.call(b, k)) errs.push([k, "a bars chart does not support this field"]);
        });
        if (b.series.length !== 1) errs.push(["series", "a bars chart needs exactly one series"]);
        else if (isObj(b.series[0]) && Array.isArray(b.series[0].values)) b.series[0].values.forEach(function (v, j) {
          if (typeof v === "number" && v < 0) errs.push(["series[0].values[" + j + "]", "a bars chart cannot show a negative value"]);
        });
        return;
      }
      if (b.chart === "area" && b.series.length > 1) b.series.forEach(function (s, i) {
        if (isObj(s) && Array.isArray(s.values)) s.values.forEach(function (v, j) {
          if (v === null) errs.push(["series[" + i + "].values[" + j + "]", STACK_NULL]);
        });
      });
      if (b.chart !== "doughnut" && !scatter) {
        if (b.x_axis === "date") labels.forEach(function (l, i) {
          if (typeof l !== "string" || !isDateOnly(l)) errs.push(["labels[" + i + "]", "x_axis \"date\" needs ISO dates YYYY-MM-DD (got " + JSON.stringify(l) + ")"]);
        });
        return;
      }
      ["horizontal", "x_axis"].forEach(function (k) {
        if (Object.prototype.hasOwnProperty.call(b, k)) errs.push([k, "a " + b.chart + " chart does not support this field"]);
      });
      if (scatter) return;
      if (b.series.length !== 1) errs.push(["series", "a doughnut needs exactly one series"]);
      else if (isObj(b.series[0]) && Array.isArray(b.series[0].values) && b.series[0].values.indexOf(null) >= 0)
        errs.push(["series[0].values", "a doughnut cannot contain null"]);
    },
    progress: function (b, errs) {
      b.items.forEach(function (m, i) {
        var p = "items[" + i + "].";
        if (typeof m.max === "number" && m.max <= 0) errs.push([p + "max", "must be greater than 0"]);
        if (m.max === undefined) ["format", "currency"].forEach(function (k) {
          if (m[k] !== undefined) errs.push([p + k, "needs max: without it value is a percent"]);
        });
      });
    },
    table: function (b, errs) {
      if (!Array.isArray(b.columns) || !Array.isArray(b.rows)) return;
      if (typeof b.row_key === "string" && !b.columns.some(function (c) { return isObj(c) && c.key === b.row_key; }))
        errs.push(["row_key", "no column with this key"]);
      var keys = [], firstVisible = true, hasPrimary = false;
      b.columns.forEach(function (c, i) {
        if (isObj(c) && c.primary === true) {
          if (c.hidden === true) errs.push(["columns[" + i + "].primary", "primary cannot be on a hidden column"]);
          else if (firstVisible) errs.push(["columns[" + i + "].primary", "primary cannot be on the first visible column (it is the card title)"]);
          else if (hasPrimary) errs.push(["columns[" + i + "].primary", "at most one column can be primary"]);
          hasPrimary = true;
        }
        if (isObj(c) && c.hidden !== true) firstVisible = false;
        if (!isObj(c) || typeof c.key !== "string") return;
        if (keys.indexOf(c.key) >= 0) errs.push(["columns[" + i + "].key", "duplicate column key " + JSON.stringify(c.key)]);
        keys.push(c.key);
        if (c.relative === true && c.type !== "date" && c.type !== "datetime")
          errs.push(["columns[" + i + "].relative", "relative needs a date or datetime column (column " + JSON.stringify(c.key) + " is " + (c.type || "text") + ")"]);
        if (typeof c.tone_after === "number") {
          if (c.type !== "date" && c.type !== "datetime") errs.push(["columns[" + i + "].tone_after", "tone_after needs a date or datetime column (column " + JSON.stringify(c.key) + " is " + (c.type || "text") + ")"]);
          else if (c.tone_after < 0) errs.push(["columns[" + i + "].tone_after", "must not be negative"]);
        }
      });
      b.rows.forEach(function (r, i) {
        if (isObj(r)) Object.keys(r).forEach(function (k) {
          var ci = keys.indexOf(k);
          if (ci < 0) { errs.push(["rows[" + i + "]." + k, "no column with this key"]); return; }
          var type = b.columns[ci].type, x = r[k], listy = type === "badges" || type === "tags";
          if (type === "link" && x !== null && !isObj(x)) { errs.push(["rows[" + i + "]." + k, "a link column needs {\"text\": ..., \"url\": ...} or null"]); return; }
          if (type !== "link" && isObj(x)) { errs.push(["rows[" + i + "]." + k, "a {text, url} cell needs a column of type link"]); return; }
          if (type === "tags" && Array.isArray(x) && x.some(isObj)) { errs.push(["rows[" + i + "]." + k, "a {text, tone, url} badge needs a column of type badges"]); return; }
          if (Array.isArray(x) && !listy) { errs.push(["rows[" + i + "]." + k, "an array needs a badges or tags column"]); return; }
          if (listy && x !== null && !Array.isArray(x)) { errs.push(["rows[" + i + "]." + k, "a " + type + " cell is an array of strings or null"]); return; }
          if (type === "boolean" && x !== null && typeof x !== "boolean") { errs.push(["rows[" + i + "]." + k, "a boolean cell is true, false or null"]); return; }
          if (x === null || (type !== "date" && type !== "datetime")) return;
          if (typeof x !== "string" || !(type === "date" ? isDateOnly(x) || isDateTime(x) : isDateTime(x)))
            errs.push(["rows[" + i + "]." + k, type === "date" ? "expected an ISO date YYYY-MM-DD or an RFC 3339 datetime" : "expected an RFC 3339 datetime such as 2026-11-24T09:30:00Z"]);
        });
      });
      var visible = b.columns.filter(function (c) { return isObj(c) && c.hidden !== true; });
      if (!visible.length) errs.push(["columns", "at least one column must be visible (not hidden)"]);
      function colOf(k) { var ci = keys.indexOf(k); return ci < 0 ? null : b.columns[ci]; }
      (Array.isArray(b.filters) ? b.filters : []).forEach(function (k, i) {
        if (!colOf(k)) errs.push(["filters[" + i + "]", "no column with this key"]);
      });
      (Array.isArray(b.toggles) ? b.toggles : []).forEach(function (t, i) {
        if (!isObj(t)) return;
        var c = colOf(t.column);
        if (!c) errs.push(["toggles[" + i + "].column", "no column with this key"]);
        else if (c.type !== "boolean") errs.push(["toggles[" + i + "].column", "a toggle needs a boolean column (column " + JSON.stringify(t.column) + " is " + (c.type || "text") + ")"]);
      });
      if (typeof b.row_tone === "string") {
        if (!colOf(b.row_tone)) errs.push(["row_tone", "no column with this key"]);
        else b.rows.forEach(function (r, i) {
          if (isObj(r) && r[b.row_tone] !== undefined && r[b.row_tone] !== null && TONES.indexOf(r[b.row_tone]) < 0)
            errs.push(["rows[" + i + "]." + b.row_tone, "row_tone values are good, warn, bad, info or null (got " + JSON.stringify(r[b.row_tone]) + ")"]);
        });
      }
      var totals = Array.isArray(b.totals) ? b.totals : [];
      totals.forEach(function (t, i) {
        var ci = keys.indexOf(t);
        if (ci < 0) errs.push(["totals[" + i + "]", "no column with this key"]);
        else if (b.columns[ci].hidden === true) errs.push(["totals[" + i + "]", "a hidden column cannot be totalled"]);
        else if (TOTAL_TYPES.indexOf(b.columns[ci].type || "text") < 0)
          errs.push(["totals[" + i + "]", "only number, currency and duration columns can be totalled (column " + JSON.stringify(t) + " is " + (b.columns[ci].type || "text") + ")"]);
      });
      if (b.totals_label !== undefined && !totals.length) errs.push(["totals_label", "needs totals"]);
      if (totals.length && visible.every(function (c) { return totals.indexOf(c.key) >= 0; })) errs.push(["totals", "leave at least one column untotalled to carry the label"]);
      if (typeof b.sort_by === "string" && keys.indexOf(b.sort_by) < 0) errs.push(["sort_by", "no column with this key"]);
    },
    image: function (b, errs) {
      var hasSrc = b.src !== undefined, hasImgs = Array.isArray(b.images);
      if (hasSrc && hasImgs) errs.push(["images", "give either src or images, not both"]);
      else if (!hasSrc && !hasImgs) errs.push(["src", "required (or give images for a gallery)"]);
      else if (hasImgs && b.images.length === 0) errs.push(["images", "must not be empty"]);
      else if (hasSrc && (typeof b.alt !== "string" || b.alt.trim() === "")) errs.push(["alt", "required with src"]);
      if (b.alt !== undefined && hasImgs) errs.push(["alt", "not allowed with images; set alt on each image"]);
    },
    timeline: function (b, errs) {
      var seen = false;
      b.items.forEach(function (it, i) {
        if (!isObj(it) || it.state !== "now") return;
        if (seen) errs.push(["items[" + i + "].state", "only one timeline item can be now"]);
        seen = true;
      });
    },
    quote: function (b, errs) {
      if (b.size === "pull" && b.title !== undefined) errs.push(["title", "not rendered on a pull quote; remove it or use size normal"]);
    },
    comparison: function (b, errs) {
      if (!Array.isArray(b.options)) return;
      if (b.options.length < 2) errs.push(["options", "needs at least 2 options"]);
      var rec = b.options.filter(function (o) { return isObj(o) && o.recommended === true; });
      if (rec.length > 1) errs.push(["options", "at most one option may be recommended"]);
      if (!Array.isArray(b.criteria)) return;
      if (b.criteria.length < 1 || b.criteria.length > 8) errs.push(["criteria", "needs 1 to 8 criteria (got " + b.criteria.length + ")"]);
      if (b.options.length > 4) errs.push(["options", "a comparison with criteria takes 2 to 4 options (got " + b.options.length + ")"]);
      if (b.options.some(function (o) { return isObj(o) && (o.pros != null || o.cons != null); })) errs.push(["criteria", "use criteria or pros/cons, not both"]);
      b.criteria.forEach(function (c, i) {
        if (isObj(c) && Array.isArray(c.values) && c.values.length !== b.options.length)
          errs.push(["criteria[" + i + "].values", b.options.length + " options need " + b.options.length + " values, got " + c.values.length]);
      });
    }
  };

  function validateBlock(b) {
    var errs = [];
    if (!isObj(b)) return [["type", "block must be an object"]];
    if (typeof b.type !== "string" || !Object.prototype.hasOwnProperty.call(SCHEMA, b.type)) {
      return [["type", "unknown block type " + JSON.stringify(b.type) + " (expected one of " + Object.keys(SCHEMA).join(", ") + ")"]];
    }
    var schema = SCHEMA[b.type];
    Object.keys(b).forEach(function (k) {
      if (k !== "type" && !Object.prototype.hasOwnProperty.call(schema, k))
        errs.push([k, b.type === "section" && SECTION_NO.indexOf(k) >= 0 ? "a section is a heading, not a box: it takes no " + k : "unknown field"]);
    });
    Object.keys(schema).forEach(function (k) { check(b[k], schema[k], k, errs); });
    if (b.collapsed === true && Object.prototype.hasOwnProperty.call(schema, "collapsed") && (typeof b.title !== "string" || b.title.trim() === ""))
      errs.push(["collapsed", "needs a title: the title is the line left showing when the block is closed"]);
    if (b.count === true && (typeof b.title !== "string" || b.title.trim() === ""))
      errs.push(["count", "needs a title: the count is shown after it"]);
    if (b.break_before === true) {
      if (b.tab !== undefined) errs.push(["break_before", "a tabbed block cannot also be break_before: a tab panel is not a page"]);
      else if (ROWSPAN.indexOf(b.span) >= 0) errs.push(["break_before", "a span: " + b.span + " block cannot also be break_before: it shares its row with a neighbour"]);
    }
    if (typeof b.tab === "string") {
      if (b.tab.trim() === "") errs.push(["tab", "must not be empty"]);
      else if (b.collapsed === true) errs.push(["tab", "a tabbed block cannot also be collapsed"]);
      else if (ROWSPAN.indexOf(b.span) >= 0) errs.push(["tab", "a tabbed block cannot also be span: " + b.span]);
    }
    if (b.emphasis === "strong" && Object.prototype.hasOwnProperty.call(schema, "emphasis") && (typeof b.title !== "string" || b.title.trim() === ""))
      errs.push(["emphasis", "emphasis: strong needs a title"]);
    if (!errs.length && POST[b.type]) POST[b.type](b, errs);
    return errs;
  }
  // runs of consecutive blocks that carry a tab label: [{start, end, labels (distinct, first-seen order)}]
  function tabRuns(blocks) {
    var runs = [], cur = null;
    blocks.forEach(function (b, i) {
      var t = isObj(b) && typeof b.tab === "string" && b.tab.trim() !== "" ? b.tab : null;
      if (t === null) { cur = null; return; }
      if (!cur) { cur = { start: i, end: i, labels: [] }; runs.push(cur); }
      cur.end = i;
      if (cur.labels.indexOf(t) < 0) cur.labels.push(t);
    });
    return runs;
  }
  function validateSpec(spec) {
    var errs = [];
    if (!isObj(spec)) return [["spec", "must be a JSON object"]];
    Object.keys(spec).forEach(function (k) { if (!TOP[k]) errs.push([k, "unknown field"]); });
    Object.keys(TOP).forEach(function (k) { check(spec[k], TOP[k], k, errs); });
    if (typeof spec.stale_after === "string" && STALE_RE.test(spec.stale_after) && !(typeof spec.date === "string" && isDateTime(spec.date)))
      errs.push(["stale_after", "needs a top-level date that is a datetime: staleness is measured from it (date-only has no time of day)"]);
    if (spec.shape === undefined && spec.kind === undefined) errs.push(["shape", "shape is required (or the older kind)"]);
    else if (SHAPES.indexOf(spec.shape) >= 0 && Object.prototype.hasOwnProperty.call(KIND_SHAPE, spec.kind) && KIND_SHAPE[spec.kind] !== spec.shape)
      errs.push(["shape", 'shape "' + spec.shape + '" does not match kind "' + spec.kind + '"; remove kind']);
    if (Array.isArray(spec.blocks)) {
      var seenDec = false;
      spec.blocks.forEach(function (b, i) {
        if (!isObj(b) || b.type !== "decisions") return;
        if (seenDec) errs.push(["blocks[" + i + "].type", "only one decisions block per spec"]);
        seenDec = true;
      });
    }
    if (Array.isArray(spec.blocks)) tabRuns(spec.blocks).forEach(function (r) {
      if (r.labels.length < 2) errs.push(["blocks[" + r.start + "].tab", "a run of tabbed blocks needs at least 2 distinct tab labels (give the neighbouring blocks another tab, or drop tab)"]);
    });
    if (spec.date === undefined && Array.isArray(spec.blocks)) spec.blocks.forEach(function (b, i) {
      if (isObj(b) && Array.isArray(b.columns)) b.columns.forEach(function (c, j) {
        if (isObj(c) && c.relative === true)
          errs.push(["blocks[" + i + "].columns[" + j + "].relative", "relative needs a top-level date: ages are measured from the spec's date, not the viewer's clock"]);
        if (isObj(c) && c.tone_after !== undefined)
          errs.push(["blocks[" + i + "].columns[" + j + "].tone_after", "tone_after needs a top-level date: ages are measured from the spec's date, not the viewer's clock"]);
      });
    });
    return errs;
  }

  // ---- DOM helpers (everything is set via textContent, so content is escaped) ----
  function h(tag, cls, text) {
    var e = doc.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined && text !== null) e.textContent = text;
    return e;
  }
  // Printing: the print media type, or ?print=1 in the URL. A headless PDF
  // export lays the page out as screen until it prints, so it passes the
  // parameter; either way charts must not be captured mid-animation.
  var printing = false; // set between beforeprint and afterprint, when the print media type does not yet match
  function isPrint() {
    return printing || !!(global.matchMedia && global.matchMedia("print").matches) ||
      /[?&]print=1(&|$)/.test((global.location && global.location.search) || "");
  }
  function reducedMotion() { return !!(global.matchMedia && global.matchMedia("(prefers-reduced-motion: reduce)").matches); }
  function cssVar(n) { return getComputedStyle(doc.documentElement).getPropertyValue(n).trim(); }
  // A branded page pins its palette on the html element: data-light (the default) or data-dark, whatever the
  // device prefers. A dark brand stays dark in print too; everything else repaints light for print.
  function isDark() {
    var root = doc.documentElement;
    if (root.hasAttribute("data-dark")) return true;
    return !isPrint() && !root.hasAttribute("data-light") && !!(global.matchMedia && global.matchMedia("(prefers-color-scheme: dark)").matches);
  }

  function errorCard(title, errs) {
    var c = h("div", "error-card");
    c.setAttribute("role", "alert");
    c.append(h("b", "", title));
    var ul = h("ul");
    errs.forEach(function (e) {
      var li = h("li");
      li.append(h("code", "", e[0]), doc.createTextNode(": " + e[1]));
      ul.append(li);
    });
    c.append(ul);
    return c;
  }

  var state = { redraws: [], resizers: [] };

  // Builds the inline subset into parent with DOM nodes and textContent only, never innerHTML. A link target
  // that is not http(s) (validation already rejects it) is shown as plain text.
  // Scanned one line at a time, like the validators: a marker never spans a line break.
  function inl(parent, text) {
    String(text).split("\n").forEach(function (line, n) {
      if (n) parent.append(doc.createTextNode("\n"));
      inlineTokens(line).forEach(function (t) {
        if (t.t === "text") parent.append(doc.createTextNode(t.s));
        else if (t.t === "b") parent.append(h("strong", "", t.s));
        else if (t.t === "code") parent.append(h("code", "", t.s));
        else if (isHttp(t.href)) {
          var a = h("a", "ext", t.s);
          a.href = t.href; a.target = "_blank"; a.rel = "noopener noreferrer";
          parent.append(a);
        } else parent.append(doc.createTextNode("[" + t.s + "](" + t.href + ")"));
      });
    });
    return parent;
  }

  // an <a> built with DOM calls only; a url that is not http(s) (validation rejects it) is plain text
  function linkNode(text, href) {
    if (!isHttp(href)) return doc.createTextNode(String(text));
    var a = h("a", "ext", String(text));
    a.href = href; a.target = "_blank"; a.rel = "noopener noreferrer";
    return a;
  }

  function section(b, cls, defaultTitle) {
    var s = h("section", "block block-" + cls);
    var t = b.title || defaultTitle;
    if (t) s.append(h(state.inSec ? "h3" : "h2", "", t)); // inside a section the block title is one level down
    return s;
  }

  // "(N)" after the block title; returns the span so a table can keep it current
  function titleCount(s, b, n) {
    if (b.count !== true) return null;
    var head = s.children[0]; // section() puts the h2 first, and count needs a title
    if (!head) return null;
    var c = h("span", "count", "(" + n + ")");
    head.append(doc.createTextNode(" "), c);
    return c;
  }

  // ---- block renderers ----
  var R = {};

  R.list = function (b) {
    var s = section(b, "list");
    titleCount(s, b, b.items.length);
    if (!b.items.length) { s.append(h("p", "muted list-empty", b.empty || "Nothing here.")); return s; }
    // consecutive items sharing a group form one run under a sub-heading; the same name later starts a new run
    var runs = [], limit = b.limit || b.items.length, extra = [];
    b.items.forEach(function (it, i) {
      var g = typeof it.group === "string" && it.group !== "" ? it.group : "", run = runs[runs.length - 1];
      if (!run || run.group !== g) {
        run = { group: g, ul: h("ul", "items"), head: g ? h("h4", "list-group", g) : null, lis: [] };
        runs.push(run);
      }
      var li = h("li", it.tone ? "tone-" + it.tone : "");
      li.append(inl(h("div", "text"), it.text));
      if (it.tone && it.tone !== "info") li.append(h("span", "sr", " (" + it.tone + ")"));
      if (it.note) li.append(inl(h("div", "note"), it.note));
      if (i >= limit) { li.hidden = true; extra.push(li); }
      run.lis.push(li);
      run.ul.append(li);
    });
    runs.forEach(function (run) { if (run.head) s.append(run.head); s.append(run.ul); });
    // a run with nothing visible hides its heading too
    function sync() {
      runs.forEach(function (run) {
        var none = run.lis.every(function (li) { return li.hidden; });
        run.ul.hidden = none;
        if (run.head) run.head.hidden = none;
      });
    }
    sync();
    if (extra.length) {
      var btn = h("button", "show-all list-more", "Show " + extra.length + " more");
      btn.type = "button";
      btn.setAttribute("aria-expanded", "false");
      btn.addEventListener("click", function () {
        var open = btn.getAttribute("aria-expanded") !== "true";
        extra.forEach(function (li) { li.hidden = !open; });
        sync();
        btn.setAttribute("aria-expanded", open ? "true" : "false");
        btn.textContent = open ? "Show fewer" : "Show " + extra.length + " more";
      });
      s.append(btn);
    }
    return s;
  };

  // note: one quiet line or paragraph with a rule in the tone colour
  R.note = function (b) {
    var s = section(b, "note"), tone = b.tone || "info", p = h("p", "note-body note-" + tone);
    inl(p, b.text);
    if (tone !== "info") p.append(h("span", "sr", " (" + tone + ")"));
    s.append(p);
    return s;
  };

  // ---- decisions ----
  // The text of a decision as plain words: inline markers removed, links reduced to their label, one line.
  function plainText(text) {
    return inlineTokens(String(text).replace(/\s*\n\s*/g, " ")).map(function (t) { return t.s; }).join("").trim();
  }
  // What a tapped option proposes to the viewer's feedback composer. n is the item's number among the open items.
  function decisionMessage(n, text, option) {
    return "Decision " + n + " \"" + plainText(text) + "\": " + option;
  }
  function openDecisions(spec) {
    var n = 0;
    if (isObj(spec) && Array.isArray(spec.blocks)) spec.blocks.some(function (b) {
      if (!isObj(b) || b.type !== "decisions" || !Array.isArray(b.items)) return false;
      b.items.forEach(function (it) { if (isObj(it) && it.status !== "decided") n++; });
      return true;
    });
    return n;
  }
  // the viewer's message type, split so a branded page's source never names the tool
  var FEEDBACK_TYPE = "agent" + "ctl:feedback";
  // Buttons: not branded (client-facing), not print. Outside the viewer they fall back to a copy box (sendFeedback).
  function decisionButtons() {
    var root = doc.documentElement;
    return !isPrint() && !(root.hasAttribute("data-light") || root.hasAttribute("data-dark"));
  }
  // The app's link to this artifact, from the page's own path (/a/<id>/... or /a/t/<token>/<id>/...); "" for any other path.
  function appLink(loc) {
    var m = /^\/a\/t\/[^\/]+\/([^\/]+)\/(?:(\d+)(?:\/|$))?/.exec(loc.pathname || "") || /^\/a\/([^\/]+)\/(?:(\d+)(?:\/|$))?/.exec(loc.pathname || "");
    return m ? loc.origin + "/#/artifacts/" + m[1] + (m[2] ? "/" + m[2] : "") : "";
  }
  // Propose text to the viewer's feedback composer. Outside the viewer nobody listens, so show the text to copy
  // in a box right after anchor, with a link to open the page in the app.
  function sendFeedback(text, anchor) {
    if (global.parent !== global) { global.parent.postMessage({ type: FEEDBACK_TYPE, text: text }, "*"); return; }
    var box = anchor.nextSibling;
    if (!box || String(box.className).split(" ").indexOf("send-fallback") < 0) {
      box = h("div", "send-fallback");
      anchor.parentNode.insertBefore(box, anchor.nextSibling);
    }
    var ta = h("textarea", "send-text");
    ta.readOnly = true;
    ta.setAttribute("readonly", "");
    ta.setAttribute("aria-label", "Text to copy");
    ta.rows = Math.max(2, Math.min(6, Math.ceil(text.length / 48)));
    ta.value = text;
    var copy = h("button", "send-copy", "Copy");
    copy.type = "button";
    var status = h("span", "sr");
    status.setAttribute("role", "status");
    function done() {
      copy.textContent = "Copied";
      status.textContent = "Copied to clipboard";
      global.setTimeout(function () { copy.textContent = "Copy"; status.textContent = ""; }, 2000);
    }
    function legacy() {
      ta.select();
      try { if (doc.execCommand("copy")) done(); } catch (e) { /* the text stays selected */ }
    }
    copy.addEventListener("click", function () {
      var cb = global.navigator && global.navigator.clipboard;
      if (cb && cb.writeText) cb.writeText(text).then(done, legacy); else legacy();
    });
    box.replaceChildren(ta, copy, status);
    var url = appLink(global.location || {});
    var p = h("p", "send-open", "Not sent from here. Copy it" + (url ? ", or " : "."));
    if (url) {
      var a = h("a", "", "open this page in the app");
      a.href = url;
      p.append(a, doc.createTextNode(" to send it."));
    }
    box.append(p);
    ta.rows = 2;
    while (ta.scrollHeight > ta.clientHeight && ta.rows < 6) ta.rows++;
    ta.focus();
    ta.select();
  }
  R.decisions = function (b) {
    var items = b.items, open = items.filter(function (it) { return it.status !== "decided"; });
    var done = items.filter(function (it) { return it.status === "decided"; });
    var s = h("section", "block decisions" + (open.length ? " open" : ""));
    var defTitle = "Decisions needed";
    s.append(h("h2", "dec-head", open.length ? (b.title || defTitle) + " \u00b7 " + open.length : (b.title && b.title !== defTitle ? b.title : "Decisions")));
    var buttons = decisionButtons(), today = state.specDay || "";
    var ol = h("ol", "dec-list");
    open.forEach(function (it, i) {
      var li = h("li", "dec-item");
      var main = h("div", "dec-main");
      li.append(main);
      main.append(inl(h("div", "dec-text"), it.text));
      var meta = h("p", "dec-meta"), first = true;
      function part(node, cls) {
        if (!first) meta.append(doc.createTextNode(" \u00b7 "));
        first = false;
        if (cls) { var sp = h("span", cls); sp.append(node); meta.append(sp); } else meta.append(node);
      }
      if (it.detail) part(inl(h("span"), it.detail));
      if (it.owner) part(doc.createTextNode("Owner: " + it.owner), "nw");
      if (it.due) {
        var day = it.due.slice(0, 10), late = today !== "" && day < today;
        part(doc.createTextNode("by " + fmt.date(day) + (late ? " (overdue)" : "")), late ? "overdue nw" : "nw");
      }
      if (!first) main.append(meta);
      if (it.options) {
        var line = h("p", "dec-line" + (buttons ? " alt" : ""));
        line.append(doc.createTextNode("Options: "));
        it.options.forEach(function (o, j) {
          if (j) line.append(doc.createTextNode(" \u00b7 "));
          if (o === it.recommended) line.append(h("b", "", o + " (recommended)"));
          else line.append(doc.createTextNode(o));
        });
        if (buttons) {
          var row = h("div", "dec-btns"), pick = [];
          it.options.forEach(function (o) {
            var btn = h("button", "dec-btn" + (o === it.recommended ? " rec" : ""), o);
            btn.type = "button";
            if (o === it.recommended) btn.append(h("span", "sr", " (recommended)"));
            btn.addEventListener("click", function () {
              if (global.parent === global) pick.forEach(function (x) { x.setAttribute("aria-pressed", x === btn ? "true" : "false"); });
              sendFeedback(decisionMessage(i + 1, it.text, o), row);
            });
            pick.push(btn);
            row.append(btn);
          });
          li.append(row);
        }
        li.append(line);
      }
      ol.append(li);
    });
    if (open.length) s.append(ol);
    if (done.length) {
      var dl = h("ul", "dec-done");
      done.forEach(function (it) {
        var li = h("li", "dec-item");
        li.append(h("span", "dec-check"), h("span", "sr", "Decided: "));
        var body = h("div", "dec-body");
        body.append(inl(h("div", "dec-text"), it.text), h("p", "dec-answer", it.answer));
        li.append(body);
        dl.append(li);
      });
      s.append(dl);
    }
    state.decisions = { open: open.length, title: b.title || defTitle }; // K5's contents list reads this
    return s;
  };

  // Callouts are stacked (one column, a rule between items) when any item is long, on a phone and in print;
  // otherwise a grid of bordered cards: 2 columns for 2 or 4 items, 3 for 3, 5 or 6.
  var LONG_CALLOUT_WORDS = 25;
  function wordCount(t) { var m = String(t || "").trim().match(/\S+/g); return m ? m.length : 0; }
  function calloutCols(n) { return n === 2 || n === 4 ? 2 : 3; }
  function calloutLayout(items, narrow, print) {
    if (print || narrow) return "stack";
    return items.some(function (it) { return wordCount(it.text) > LONG_CALLOUT_WORDS; }) ? "stack" : "grid";
  }
  R.summary = function (b) {
    var s = section(b, "summary"), g = h("div", "callouts");
    titleCount(s, b, b.items.length);
    b.items.forEach(function (it) {
      var tone = it.tone || "info";
      var c = h("div", "callout " + tone);
      var dot = h("span", "dot");
      dot.setAttribute("aria-hidden", "true");
      c.append(dot);
      if (it.title) c.append(h("b", "", it.title));
      var body = h("div", "body");
      inl(body, it.text);
      c.append(body);
      if (tone !== "info") c.append(h("span", "sr", " (" + tone + ")"));
      g.append(c);
    });
    function layout() {
      g.setAttribute("data-layout", calloutLayout(b.items, isNarrow(), isPrint()));
      g.setAttribute("data-cols", String(calloutCols(b.items.length)));
    }
    layout();
    state.redraws.push(layout);
    s.append(g);
    return s;
  };

  // a label with a word too long to fit a phone tile is truncated with an ellipsis instead of broken mid-word
  function longWord(label) {
    return String(label).split(/\s+/).some(function (w) { return w.length > 16; });
  }

  // the delta line of a kpi tile or a hero stat: arrow, sign and good/bad colour; exactly zero is "no change"
  // (muted, no arrow, whatever the trend says). One function, so a hero and a kpi always agree.
  function deltaEl(k, type, whole, cls) {
    var none = k.delta === 0;
    var d = h("div", cls + " " + (none ? "none" : k.trend && k.trend !== "neutral" ? k.trend : ""));
    var text = none ? "no change" : isNum(k.delta) ? fmt.signed(type, k.delta, k.currency, whole) : String(k.delta);
    var first = text.charAt(0);
    var arrow = first === "+" ? "▲ " : first === "-" || first === "−" ? "▼ " : "";
    d.append(doc.createTextNode(arrow + text));
    if (!none && (k.trend === "good" || k.trend === "bad")) d.append(h("span", "sr", " (" + k.trend + ")"));
    return d;
  }
  // whole amounts: one group per block, so every currency value, delta and spark point of a block share their decimals
  function wholeOf(items) {
    var cur = [];
    items.forEach(function (k) {
      if (k.format !== "currency") return;
      cur.push(k.value, k.delta);
      (k.spark || []).forEach(function (v) { cur.push(v); });
      (k.breakdown || []).forEach(function (r) { cur.push(r.value); });
    });
    return fmt.allWhole(cur);
  }

  // A hero leads the page: one to three big numbers (stat), a big sentence (statement) or a big picture (figure).
  R.hero = function (b) {
    var s = h("section", "block hero");
    s.setAttribute("data-variant", b.variant);
    if (b.variant === "statement") {
      if (b.label) s.append(h("div", "hero-label", b.label));
      s.append(inl(h("p", "hero-statement"), b.text));
      return s;
    }
    if (b.variant === "figure") {
      var fig = h("figure", "hero-figure"), img = h("img");
      img.src = b.src; img.alt = b.alt; img.loading = "lazy";
      fig.append(img);
      if (b.caption) fig.append(h("figcaption", "", b.caption));
      s.append(fig);
      return s;
    }
    var whole = wholeOf(b.items), many = b.items.length > 1, one = b.items[0];
    var left = many ? s : h("div", "hero-left"), wrap = many ? h("div", "hero-row") : left;
    if (b.label) left.append(h("div", "hero-label", b.label));
    if (many) s.append(wrap);
    if (b.size === "md") s.classList.add("hero-md");
    b.items.forEach(function (k) {
      var type = k.format || "number", cell = many ? h("div", "hero-stat") : h("div", "hero-main");
      if (many) cell.append(h("div", "hero-label", k.label));
      var v = h("div", "hero-value" + (k.tone ? " tone-" + k.tone : ""), fmt.by(type, k.value, k.currency, whole));
      if (isNil(k.value)) { v.textContent = "unknown"; v.classList.add("unknown"); }
      else if (k.unit) v.append(h("small", "", " " + k.unit));
      if (k.tone && k.tone !== "info") v.append(h("span", "sr", " (" + k.tone + ")"));
      cell.append(v);
      if (!isNil(k.delta)) cell.append(deltaEl(k, type, whole, "hero-delta"));
      wrap.append(cell);
    });
    if (b.note) left.append(inl(h("p", "hero-note"), b.note));
    var sp = !many && one.spark ? spark(one.spark, one.trend, one.format || "number", one.currency, whole, one.tone || "none") : null;
    if (sp) { // left column and trend line in a grid, drawn side by side only when the block itself is wide enough (kit.css)
      var grid = h("div", "hero-grid");
      grid.append(left, sp);
      s.append(grid);
      s.classList.add("split");
    } else if (!many) s.append(left);
    return s;
  };

  R.kpis = function (b) {
    var s = section(b, "kpis"), g = h("div", "kpis");
    var whole = wholeOf(b.items);
    b.items.forEach(function (k) {
      var type = k.format || "number";
      var c = h("div", "kpi");
      var lab = h("div", "label");
      if (k.url && isHttp(k.url)) {
        var a = h("a", "kpi-link", k.label);
        a.href = k.url; a.target = "_blank"; a.rel = "noopener noreferrer";
        lab.append(a);
      } else lab.textContent = k.label;
      c.append(lab);
      var v = h("div", "value" + (k.tone ? " tone-" + k.tone : ""), fmt.by(type, k.value, k.currency, whole));
      if (k.tone && k.tone !== "info") v.append(h("span", "sr", " (" + k.tone + ")"));
      if (isNil(k.value)) v.classList.add("unknown");
      c.append(v);
      if (!isNil(k.delta)) c.append(deltaEl(k, type, whole, "del" + "ta") /* split: a quoted key in the page would read as a compared kpi (see artifact_render_test) */);
      if (k.note) c.append(h("div", "note", k.note));
      if (k.spark) { var sp = spark(k.spark, k.trend, type, k.currency, whole); if (sp) c.append(sp); }
      if (k.breakdown && k.breakdown.length) {
        var ul = h("ul", "breakdown");
        k.breakdown.forEach(function (r) {
          var li = h("li");
          var lab = h("span", longWord(r.label) ? "lab trunc" : "lab", r.label);
          lab.title = String(r.label);
          li.append(lab, h("span", "val", fmt.by(type, r.value, k.currency, whole)));
          ul.append(li);
        });
        c.append(ul);
      }
      g.append(c);
    });
    s.append(g);
    return s;
  };

  // A small inline trend line, drawn with SVG DOM calls (no Chart.js, so it works offline and in print).
  // null is a gap; the colour follows the tile's trend tone or is muted.
  var SVGNS = "http://www.w3.org/2000/svg";
  function svgEl(name, attrs) {
    var e = doc.createElementNS(SVGNS, name);
    Object.keys(attrs || {}).forEach(function (k) { e.setAttribute(k, String(attrs[k])); });
    return e;
  }
  // "99.9%" and "99.94%" read as "99.90%" and "99.94%": both ends of a range get the same decimals
  function samePrecision(a, b) {
    var re = /^(-?\d[\d,]*)(?:\.(\d+))?%$/, ma = re.exec(a), mb = re.exec(b);
    if (!ma || !mb) return [a, b];
    var d = Math.max((ma[2] || "").length, (mb[2] || "").length);
    function pad(m) { var f = m[2] || ""; while (f.length < d) f += "0"; return m[1] + (d ? "." + f : "") + "%"; }
    return [pad(ma), pad(mb)];
  }
  function spark(values, trend, type, code, whole, big) {
    var nums = values.filter(function (v) { return v !== null; });
    if (nums.length < 2) return null;
    var W = big ? 480 : 120, H = big ? 190 : 28, pad = big ? 8 : 3, lo = Math.min.apply(null, nums), hi = Math.max.apply(null, nums);
    var svg = svgEl("svg", { "class": "spark " + (big ? "big tone-" + (typeof big === "string" ? big : "none") : trend === "good" || trend === "bad" ? trend : "muted"), viewBox: "0 0 " + W + " " + H, width: W, height: H, role: "img",
      "aria-label": "Trend over " + values.length + " points, from " + fmt.number(nums[0]) + " to " + fmt.number(nums[nums.length - 1]) });
    function px(i) { return pad + (values.length === 1 ? 0 : i * (W - 2 * pad) / (values.length - 1)); }
    function py(v) { return hi === lo ? H / 2 : H - pad - (v - lo) * (H - 2 * pad) / (hi - lo); }
    var run = [];
    function flush() {
      if (run.length > 1) svg.append(svgEl("polyline", { points: run.join(" "), fill: "none" }));
      else if (run.length === 1) { var p = run[0].split(","); svg.append(svgEl("circle", { cx: p[0], cy: p[1], r: 1.5, "class": "pt" })); }
      run = [];
    }
    var last = null, gap = false;
    values.forEach(function (v, i) {
      if (v === null) { flush(); gap = true; return; }
      // a gap between two known points is bridged with a dashed segment; leading and trailing gaps are not
      if (gap && last) svg.append(svgEl("line", { x1: last[0].toFixed(1), y1: last[1].toFixed(1), x2: px(i).toFixed(1), y2: py(v).toFixed(1), "class": "bridge" }));
      gap = false;
      run.push(px(i).toFixed(1) + "," + py(v).toFixed(1));
      last = [px(i), py(v)];
    });
    flush();
    svg.append(svgEl("circle", { cx: last[0].toFixed(1), cy: last[1].toFixed(1), r: big ? 3.5 : 2.5, "class": "pt" }));
    var wrap = h("div", "spark-wrap");
    var ends = [fmt.by(type, nums[0], code, whole), fmt.by(type, nums[nums.length - 1], code, whole)]; // first to last, the direction the line runs
    if (type === "percent") ends = samePrecision(ends[0], ends[1]);
    wrap.append(svg);
    if (ends[0] !== ends[1]) wrap.append(h("div", "spark-range", ends[0] + " to " + ends[1])); // a flat line has no range to name
    return wrap;
  }

  // sort value of a cell: badges sort by their first element, tags by their joined text, booleans false before true
  // a badges element is a string or {text, tone}; filter, search and sort all use the text
  function elemText(e) { return isObj(e) ? String(e.text) : String(e); }
  function sortKey(c, v) {
    if (c.type === "badges") return Array.isArray(v) && v.length ? elemText(v[0]) : null;
    if (c.type === "tags") return Array.isArray(v) && v.length ? v.join(" ") : null;
    if (c.type === "boolean") return typeof v === "boolean" ? (v ? 1 : 0) : null;
    if (c.type === "link") return isObj(v) ? v.text : null; // a link sorts by its text
    return v;
  }
  function compare(type, a, b) {
    var an = isNil(a), bn = isNil(b);
    if (an || bn) return an === bn ? 0 : an ? 1 : -1; // unknown always last (handled by caller for direction)
    if (type === "date" || type === "datetime") return Date.parse(a) - Date.parse(b) || 0;
    if (isNum(a) && isNum(b)) return a - b;
    if (isObj(a) && isObj(b)) return String(a.text).localeCompare(String(b.text), "en", { numeric: true });
    return String(a).localeCompare(String(b), "en", { numeric: true });
  }

  // the distinct values a cell offers a filter: the elements of a badges/tags cell, else the cell itself
  function cellValues(v) {
    if (Array.isArray(v)) return v.map(elemText).filter(function (x) { return x !== ""; });
    if (isObj(v)) return v.text === "" ? [] : [String(v.text)]; // a link cell filters and searches by its text
    return isNil(v) ? [] : [String(v)];
  }
  // the text a search matches in one cell: only text-like columns take part
  var SEARCH_TYPES = ["text", "status", "link", "badges", "tags"];
  function searchText(c, v) {
    if (SEARCH_TYPES.indexOf(c.type || "text") < 0) return "";
    return cellValues(v).join(" ");
  }
  // Rows that pass every control, ANDed: each chosen filter value, the search text and each toggle.
  // st = { filters: {key: value}, q: string, toggles: [checked, ...] }; the order of rows is kept.
  // A row's identity across revisions, as render computes it: a non-empty string, a number as its decimal
  // string, a link cell's text; anything else has none (null). Must match keyOf in internal/artifactkit/compare.go.
  function rowKey(v) {
    if (typeof v === "string") return v === "" ? null : v;
    if (typeof v === "number" && isFinite(v)) return String(v);
    if (isObj(v) && typeof v.text === "string" && v.text !== "") return v.text;
    return null;
  }
  // what _meta says about the table at spec index `index`: {new, changed, gone, key} or null when nothing applies
  // (no _meta, an index that is not a table with a row_key naming a column, a malformed entry)
  function compareMarks(meta, blocks, index) {
    if (!isObj(meta) || !isObj(meta.tables) || !Array.isArray(blocks)) return null;
    var mt = meta.tables[String(index)], b = blocks[index];
    if (!isObj(mt) || !isObj(b) || b.type !== "table" || typeof b.row_key !== "string" || !Array.isArray(b.columns)) return null;
    if (!b.columns.some(function (c) { return isObj(c) && c.key === b.row_key; })) return null;
    function set(a) {
      var o = Object.create(null);
      (Array.isArray(a) ? a : []).forEach(function (k) { if (typeof k === "string") o[k] = true; });
      return o;
    }
    var nw = set(mt.new), ch = set(mt.changed), m = { key: b.row_key, new: nw, changed: ch, nNew: 0, nChanged: 0,
      gone: typeof mt.gone === "number" && mt.gone > 0 ? mt.gone : 0 };
    // the note counts rows that carry a mark, not keys: a key that matches no row is ignored
    (Array.isArray(b.rows) ? b.rows : []).forEach(function (r) {
      var k = isObj(r) ? markOf(m, r) : "";
      if (k === "new") m.nNew++; else if (k === "changed") m.nChanged++;
    });
    return m;
  }
  function markOf(marks, row) {
    var k = rowKey(row[marks.key]);
    return k === null ? "" : marks.new[k] ? "new" : marks.changed[k] ? "changed" : "";
  }
  // "3 new, 1 changed, 2 gone since Nov 24, 2026"; zero parts are left out
  function compareNote(marks, cmp) {
    var parts = [];
    if (marks.nNew) parts.push(marks.nNew + " new");
    if (marks.nChanged) parts.push(marks.nChanged + " changed");
    if (marks.gone) parts.push(marks.gone + " gone");
    return parts.length ? parts.join(", ") + " since " + compareSince(cmp) : "No changes since " + compareSince(cmp);
  }
  function compareSince(cmp) {
    return isObj(cmp) && typeof cmp.date === "string" && cmp.date.length >= 10 && isDateOnly(cmp.date.slice(0, 10)) ? fmt.date(cmp.date.slice(0, 10))
      : isObj(cmp) && typeof cmp.rev === "number" ? "rev " + cmp.rev : "the previous revision";
  }
  // the same sentence as a paragraph, with the row dots (● new, ○ changed) written in front of their counts so the marks are explained
  function compareNoteEl(marks, cmp) {
    var p = h("p", "chart-note compare-note"), first = true;
    function part(n, word, glyph) {
      if (!n) return;
      if (!first) p.append(doc.createTextNode(", "));
      first = false;
      if (glyph) { var g = h("span", "mk " + word, glyph); g.setAttribute("aria-hidden", "true"); p.append(g, doc.createTextNode(" ")); }
      p.append(doc.createTextNode(n + " " + word));
    }
    part(marks.nNew, "new", "●");
    part(marks.nChanged, "changed", "○");
    part(marks.gone, "gone", "");
    p.append(doc.createTextNode((first ? "No changes since " : " since ") + compareSince(cmp)));
    return p;
  }
  function markDot(kind) {
    var f = h("span", "mark-wrap");
    f.append(h("span", "mark " + kind), h("span", "sr", kind + " "));
    return f;
  }

  function visibleRows(columns, rows, opts, st) {
    var byKey = {};
    columns.forEach(function (c) { byKey[c.key] = c; });
    var q = ((st && st.q) || "").trim().toLowerCase();
    var toggles = opts.toggles || [];
    return rows.filter(function (r) {
      var f = (st && st.filters) || {};
      for (var k in f) if (f[k] !== "" && cellValues(r[k]).indexOf(f[k]) < 0) return false;
      if (st && st.changedOnly && opts.mark && !opts.mark(r)) return false;
      for (var i = 0; i < toggles.length; i++) {
        var on = !!(st && st.toggles && st.toggles[i]);
        if (toggles[i].mode === "include") { if (!on && r[toggles[i].column] === true) return false; }
        else if (on && r[toggles[i].column] !== true) return false;
      }
      if (q) {
        var hit = columns.some(function (c) { return searchText(c, r[c.key]).toLowerCase().indexOf(q) >= 0; });
        if (!hit) return false;
      }
      return true;
    });
  }
  function sortRows(rows, c, dir) {
    var order = rows.slice();
    if (!c) return order;
    order.sort(function (x, y) {
      var xv = sortKey(c, x[c.key]), yv = sortKey(c, y[c.key]), xn = isNil(xv), yn = isNil(yv);
      if (xn || yn) return xn === yn ? 0 : xn ? 1 : -1;
      return compare(c.type, xv, yv) * dir;
    });
    return order;
  }
  // the totals row sums the rows it is given (the visible ones): the sum of each totalled column, formatted with
  // the column's type; null and non-numeric cells are skipped. The label sits in the first visible column that is
  // not totalled.
  // fills `td` with the sum of column c over rows; returns how many cells were skipped (null or non-numeric)
  function fillTotal(c, rows, td) {
    var sum = 0, n = 0;
    rows.forEach(function (r) { if (isNum(r[c.key])) { sum += r[c.key]; n++; } });
    var skipped = rows.length - n;
    if (n) {
      td.textContent = fmt.by(c.type, sum, c.currency, WHOLE.get(c)) + (skipped ? "+" : "");
      if (skipped) {
        var why = "excludes " + skipped + " unknown value" + (skipped === 1 ? "" : "s");
        td.title = why; td.setAttribute("aria-label", td.textContent + ", " + why);
      }
    } else td.append(h("span", "unknown", UNKNOWN));
    return n ? skipped : 0;
  }
  function totalsFoot(columns, rows, totals, label, cellClass) {
    var tf = h("tfoot"), tr = h("tr", "totals"), placed = false;
    tf.skipped = 0;
    columns.forEach(function (c, ci) {
      var td = h("td", cellClass(c, ci));
      if (totals.indexOf(c.key) >= 0) tf.skipped += fillTotal(c, rows, td);
      else if (!placed) { placed = true; td.textContent = label || "Total"; }
      tr.append(td);
    });
    tf.append(tr);
    return tf;
  }

  // age of an ISO instant at `now` (ms) as "just now", "5 min", "3 h", "3 days", "2 mo", "1 yr"; a date-only value
  // on the same day reads "today". Whole units, rounded down; later than now reads "in ...".
  // A date-only value is compared by calendar day against the spec's own date (nowDay = its YYYY-MM-DD as UTC ms).
  function relativeText(v, now, nowDay) {
    var t = Date.parse(v);
    if (isNaN(t) || now === undefined || now === null) return null;
    var MIN = 60000, HOUR = 3600000, DAY = 86400000;
    var dateOnly = v.length === 10 && nowDay !== undefined && nowDay !== null;
    var d = dateOnly ? nowDay - t : now - t, ahead = d < 0, a = Math.abs(d), n, unit;
    function plural(k, one, many) { return k + " " + (k === 1 ? one : many); }
    if (!dateOnly && a < MIN) return "just now";
    if (dateOnly && a === 0) return "today";
    if (a < HOUR) { n = Math.floor(a / MIN); unit = n + " min"; }
    else if (a < DAY) { n = Math.floor(a / HOUR); unit = n + " h"; }
    else if (a < 30 * DAY) unit = plural(Math.floor(a / DAY), "day", "days");
    else if (a < 360 * DAY) unit = Math.floor(a / (30 * DAY)) + " mo";
    else unit = Math.max(1, Math.floor(a / (365 * DAY))) + " yr";
    return ahead ? "in " + unit : unit;
  }

  // a null cell shows the column's `empty` text (default "unknown"); totals keep their own "unknown"
  function emptyCell(c, td) {
    if (typeof c.empty === "string") { if (c.empty !== "") td.append(h("span", "empty-cell", c.empty)); }
    else td.append(h("span", "unknown", UNKNOWN));
  }
  // milliseconds between a date cell and the spec's date; a date-only cell is compared by calendar day
  function ageMs(v, now, nowDay) {
    var t = Date.parse(v);
    if (isNaN(t) || now === undefined || now === null) return null;
    return v.length === 10 && nowDay !== undefined && nowDay !== null ? nowDay - t : now - t;
  }
  function badgeNode(text, tone, url) {
    var cls = "badge " + tone;
    if (!url || !isHttp(url)) return h("span", cls, String(text));
    var a = h("a", cls + " badge-link", String(text));
    a.href = url; a.target = "_blank"; a.rel = "noopener noreferrer";
    return a;
  }

  // column object -> true when every non-null value of that currency column is whole
  var WHOLE = new WeakMap();
  function buildCell(c, v, td, now, nowDay) {
    if (c.type === "badges" || c.type === "tags") {
      if (v === null || v === undefined) { emptyCell(c, td); return; }
      var box = h("span", c.type === "badges" ? "badges" : "tags");
      v.forEach(function (x) {
        if (c.type !== "badges") box.append(h("span", "chip", String(x)));
        else if (isObj(x)) box.append(badgeNode(x.text, x.tone || statusTone(x.text), x.url));
        else box.append(badgeNode(x, statusTone(x)));
      });
      td.append(box);
    } else if (isNil(v)) emptyCell(c, td);
    else if (c.type === "link" && isObj(v)) td.append(linkNode(v.text, v.url));
    else if (c.type === "status") td.append(h("span", "badge " + statusTone(v), String(v)));
    else if (c.relative === true && relativeText(v, now, nowDay) !== null) {
      td.textContent = relativeText(v, now, nowDay);
      td.title = fmt.by(c.type, v, c.currency, WHOLE.get(c)); // the absolute date, for hover
    } else td.textContent = fmt.by(c.type || "text", v, c.currency, WHOLE.get(c));
    // tone_after: an older date reads in the warn colour, with a word for screen readers
    if (typeof c.tone_after === "number" && (c.type === "date" || c.type === "datetime") && !isNil(v)) {
      var age = ageMs(v, now, nowDay);
      if (age !== null && age > c.tone_after * 86400000) {
        td.className += " stale";
        td.append(h("span", "sr", " (stale)"));
      }
    }
  }

  // Row cap: at most 20 table rows (8 cards) show until "Show all N rows" is pressed.
  var ROW_CAP = 20, CARD_CAP = 8;
  // true when a table draws as cards: layout "cards", or "auto" on a phone with more than 3 visible columns or a
  // long text column. Print always draws the table.
  function tableCards(layout, narrow, print, nVisible, hasLong) {
    if (print || layout === "table") return false;
    if (layout === "cards") return true;
    return narrow && (nVisible > 3 || hasLong);
  }
  // the card's right-aligned value: the `primary` column, else the first number, currency, percent or duration
  // column after the first (the first visible column is the card title)
  function primaryColumn(vis) {
    var i;
    for (i = 1; i < vis.length; i++) if (vis[i].primary === true) return vis[i];
    for (i = 1; i < vis.length; i++) if (NUMERIC.indexOf(vis[i].type) >= 0) return vis[i];
    return null;
  }
  var NUMERIC = ["number", "percent", "currency", "duration"];

  // opts: layout, sortable, sortBy, sortDir, totals, totalsLabel, onTotals(skipped) and the interactive controls
  // filters, search, toggles, rowTone. The result is a block holding the controls bar (when there is anything
  // to show), the table (or, on a phone, the cards), the "Show all N rows" button and a "Showing N of M" note.
  function buildTable(columns, rows, opts) {
    opts = opts || {};
    var wrap = h("div", "table-wrap"), table = h("table");
    var thead = h("thead"), hr = h("tr"), tbody = h("tbody");
    var totals = opts.totals || [];
    var vis = columns.filter(function (c) { return !c.hidden; });
    if (vis.length >= 7) table.className = "many"; // print sets the type a step smaller so a wide table fits the page
    var sort = { c: null, dir: 1 };
    var ths = [];
    var filters = opts.filters || [], toggles = opts.toggles || [];
    var st = { filters: {}, q: "", changedOnly: false, toggles: toggles.map(function (t) { return t.default === true; }) };
    var marks = opts.marks || null, hasMarked = !!marks && (marks.nNew > 0 || marks.nChanged > 0);
    opts.mark = marks ? function (r) { return markOf(marks, r); } : null;
    var hasControls = filters.length > 0 || opts.search === true || toggles.length > 0 || hasMarked;
    var tfoot = null, countNote = null, expanded = false;
    function numeric(c) { return c.type === "number" || c.type === "percent" || c.type === "currency" || c.type === "duration"; }
    // the first visible column is pinned while the table scrolls sideways; a single column has nothing to pin
    function pinned(i) { return i === 0 && vis.length > 1 ? " pin" : ""; }
    // a text column with long values gets a wider minimum so a phone does not wrap a title to 3-4 lines
    var longCols = {};
    columns.forEach(function (c) {
      if (c.type && c.type !== "text") return;
      rows.forEach(function (r) { if (typeof r[c.key] === "string" && r[c.key].length >= 20) longCols[c.key] = true; });
    });
    var visLong = vis.some(function (c) { return longCols[c.key]; });
    // the controls bar also carries the sort select in card mode, so a table that can become cards needs it
    var cardable = opts.layout === "cards" || (opts.layout !== "table" && (vis.length > 3 || visLong));
    // a numeric primary is the card's right-aligned value; a text primary (a title, a description) is the card heading
    // itself and the first column drops to an ordinary label/value line
    var primary = primaryColumn(vis), headCol = vis[0];
    if (primary && NUMERIC.indexOf(primary.type) < 0) { headCol = primary; primary = null; }
    // whole amounts: a currency column with only whole values shows no decimals, in the body and the totals
    columns.forEach(function (c) {
      if (c.type === "currency") WHOLE.set(c, fmt.allWhole(rows.map(function (r) { return r[c.key]; })));
    });
    function cellClass(c, i) {
      return (numeric(c) ? "num" : c.type === "date" || c.type === "datetime" ? "nowrap" : longCols[c.key] ? "long" : "") + pinned(i);
    }
    var cardsEl = h("div", "cards"), moreBtn = h("button", "show-all"), bar = h("div", "table-controls");
    var sortLabel = null, sortSel = null, dirBtn = null;
    moreBtn.type = "button";
    moreBtn.addEventListener("click", function () { expanded = !expanded; paint(); });
    function cardNode(r) {
      var tone = opts.rowTone && TONES.indexOf(r[opts.rowTone]) >= 0 ? r[opts.rowTone] : "";
      var card = h("div", "rowcard" + (tone ? " tone-" + tone : "")), head = h("div", "rc-head"), t = h("span", "rc-title");
      buildCell(headCol, r[headCol.key], t, opts.now, opts.nowDay);
      if (opts.mark && opts.mark(r)) { t.prepend(markDot(opts.mark(r))); t.className += " marked"; } // after the cell: a text cell sets textContent
      head.append(t);
      if (primary) {
        var pv = h("span", "rc-primary"), pval = h("span", "rc-pval");
        buildCell(primary, r[primary.key], pval, opts.now, opts.nowDay);
        pv.append(h("span", "rc-plabel", primary.label), pval);
        head.append(pv);
      }
      card.append(head);
      vis.forEach(function (c) {
        if (c === headCol || c === primary) return;
        if (isNil(r[c.key]) && c.empty === "") return;
        var line = h("div", "rc-line" + (longCols[c.key] ? " long" : "")), v = h("span", "rc-val");
        buildCell(c, r[c.key], v, opts.now, opts.nowDay);
        line.append(h("span", "rc-label", c.label), v);
        card.append(line);
      });
      return card;
    }
    // the totals as a last card; .skipped is how many cells the sums left out
    function totalCard(rowsIn) {
      var card = h("div", "rowcard rc-total"), head = h("div", "rc-head");
      card.skipped = 0;
      head.append(h("span", "rc-title", opts.totalsLabel || "Total"));
      if (primary && totals.indexOf(primary.key) >= 0) {
        var pv = h("span", "rc-primary"), pval = h("span", "rc-pval");
        card.skipped += fillTotal(primary, rowsIn, pval);
        pv.append(h("span", "rc-plabel", primary.label), pval);
        head.append(pv);
      }
      card.append(head);
      vis.forEach(function (c) {
        if (c === primary || totals.indexOf(c.key) < 0) return;
        var line = h("div", "rc-line"), v = h("span", "rc-val");
        card.skipped += fillTotal(c, rowsIn, v);
        line.append(h("span", "rc-label", c.label), v);
        card.append(line);
      });
      return card;
    }
    function paint() {
      // printing shows every row, as a table: the controls are hidden, so a filtered page would silently drop rows
      var print = isPrint();
      var shown = hasControls && !print ? visibleRows(columns, rows, opts, st) : rows;
      var order = sortRows(shown, sort.c, sort.dir);
      var cards = tableCards(opts.layout, isNarrow(), print, vis.length, visLong);
      var cap = cards ? CARD_CAP : ROW_CAP, over = !print && order.length > cap;
      var upTo = over && !expanded ? cap : order.length;
      wrap.hidden = cards; cardsEl.hidden = !cards;
      bar.hidden = !hasControls && !(cards && cardable);
      if (sortLabel) { sortLabel.hidden = !cards; dirBtn.hidden = !cards; }
      tbody.replaceChildren();
      cardsEl.replaceChildren();
      // one left inset for every card when any shown row carries a tone bar, so the titles line up
      cardsEl.className = "cards" + (opts.rowTone && order.slice(0, upTo).some(function (r) { return TONES.indexOf(r[opts.rowTone]) >= 0; }) ? " toned" : "");
      if (cards) {
        order.slice(0, upTo).forEach(function (r) { cardsEl.append(cardNode(r)); });
        if (!order.length) cardsEl.append(h("p", "rc-empty", "No rows match the current filters."));
      } else {
        order.slice(0, upTo).forEach(function (r) {
          var tone = opts.rowTone && TONES.indexOf(r[opts.rowTone]) >= 0 ? r[opts.rowTone] : "";
          var tr = h("tr", tone ? "tone-" + tone : "");
          vis.forEach(function (c, ci) {
            var td = h("td", cellClass(c, ci));
            buildCell(c, r[c.key], td, opts.now, opts.nowDay);
            if (ci === 0 && opts.mark && opts.mark(r)) { td.prepend(markDot(opts.mark(r))); td.className += " marked"; }
            tr.append(td);
          });
          tbody.append(tr);
        });
        if (!order.length) {
          var er = h("tr", "empty"), ed = h("td", "", "No rows match the current filters.");
          ed.colSpan = vis.length;
          er.append(ed);
          tbody.append(er);
        }
      }
      // totals sum every row that passes the filters, capped or not, and always show
      if (totals.length) {
        var skippedN = 0;
        if (tfoot) { table.removeChild(tfoot); tfoot = null; }
        if (order.length && cards) {
          var tc = totalCard(order);
          cardsEl.append(tc);
          skippedN = tc.skipped;
        } else if (order.length) {
          tfoot = totalsFoot(vis, order, totals, opts.totalsLabel, cellClass);
          table.append(tfoot);
          skippedN = tfoot.skipped;
        }
        if (opts.onTotals) opts.onTotals(skippedN);
      }
      moreBtn.hidden = !over;
      moreBtn.setAttribute("aria-expanded", expanded ? "true" : "false");
      moreBtn.textContent = expanded ? "Show fewer rows" : "Show all " + order.length + " rows";
      // the note and the title count only speak up when a control narrows the table
      if (countNote) { countNote.textContent = "Showing " + order.length + " of " + rows.length; countNote.hidden = order.length === rows.length; }
      if (opts.onCount) opts.onCount(order.length, rows.length);
      ths.forEach(function (t) {
        if (t.c === sort.c) t.th.setAttribute("aria-sort", sort.dir === 1 ? "ascending" : "descending");
        else t.th.removeAttribute("aria-sort");
      });
      if (sortSel) {
        sortSel.value = sort.c ? sort.c.key : "";
        dirBtn.textContent = sort.dir === 1 ? "\u25B2 Ascending" : "\u25BC Descending";
        dirBtn.setAttribute("aria-label", "Sort direction: " + (sort.dir === 1 ? "ascending" : "descending") + ". Tap to reverse");
        dirBtn.disabled = !sort.c;
      }
    }
    vis.forEach(function (c, i) {
      var th = h("th", (numeric(c) ? "num" : "") + pinned(i));
      th.scope = "col";
      if (opts.sortable === false) th.append(h("span", "", c.label));
      else {
        var btn = h("button", "sort", c.label);
        btn.type = "button";
        btn.addEventListener("click", function () {
          sort = { c: c, dir: sort.c === c ? -sort.dir : 1 };
          paint();
        });
        th.append(btn);
      }
      ths.push({ c: c, th: th });
      hr.append(th);
    });
    if (opts.sortBy !== undefined) {
      sort.c = columns.filter(function (c) { return c.key === opts.sortBy; })[0] || null;
      if (opts.sortDir === "desc") sort.dir = -1;
    }
    thead.append(hr);
    table.append(thead, tbody);
    wrap.append(table);
    // the pinned first column only casts its edge shadow once the table is scrolled sideways
    // and fades out on the right edge while more columns are hidden there
    function edges() {
      wrap.className = "table-wrap" + (wrap.scrollLeft > 0 ? " scrolled" : "") + (wrap.scrollWidth - wrap.clientWidth - wrap.scrollLeft > 1 ? " more" : "");
    }
    wrap.addEventListener("scroll", edges);
    if (typeof global.ResizeObserver === "function") new global.ResizeObserver(edges).observe(wrap);

    var box = h("div", "table-block");
    function ctl(label, input, cls) {
      var l = h("label", "ctl" + (cls ? " " + cls : ""));
      if (cls === "check") l.append(input, h("span", "", label));
      else l.append(h("span", "", label), input);
      bar.append(l);
      return l;
    }
    // a change to a filter, the search or a toggle starts the row cap over
    function refilter() { expanded = false; paint(); }
    filters.forEach(function (key) {
      var c = columns.filter(function (x) { return x.key === key; })[0];
      var seen = Object.create(null);
      rows.forEach(function (r) { cellValues(r[key]).forEach(function (x) { seen[x] = true; }); });
      var sel = h("select"), all = h("option", "", "All");
      all.value = "";
      sel.append(all);
      Object.keys(seen).sort(function (a, b) { return a.localeCompare(b, "en", { numeric: true }); }).forEach(function (x) {
        var o = h("option", "", x);
        o.value = x;
        sel.append(o);
      });
      st.filters[key] = "";
      sel.addEventListener("change", function () { st.filters[key] = sel.value; refilter(); });
      ctl(c.label, sel);
    });
    if (opts.search) {
      var inp = h("input");
      inp.type = "search"; inp.placeholder = "Search";
      inp.addEventListener("input", function () { st.q = inp.value; refilter(); });
      ctl("Search", inp);
    }
    toggles.forEach(function (t, i) {
      var cb = h("input");
      cb.type = "checkbox"; cb.checked = st.toggles[i];
      cb.addEventListener("change", function () { st.toggles[i] = cb.checked; refilter(); });
      ctl(t.label, cb, "check");
    });
    if (hasMarked) {
      var co = h("input");
      co.type = "checkbox";
      co.addEventListener("change", function () { st.changedOnly = co.checked; refilter(); });
      ctl("New or changed only", co, "check");
    }
    // card mode has no header row to tap: a Sort select and a direction button share the table's sort state
    if (cardable && opts.sortable !== false) {
      sortSel = h("select");
      var none = h("option", "", "Original order");
      none.value = "";
      sortSel.append(none);
      vis.forEach(function (c) {
        var o = h("option", "", c.label);
        o.value = c.key;
        sortSel.append(o);
      });
      sortSel.addEventListener("change", function () {
        sort = { c: vis.filter(function (c) { return c.key === sortSel.value; })[0] || null, dir: sort.dir };
        paint();
      });
      sortLabel = ctl("Sort", sortSel, "sortctl");
      dirBtn = h("button", "dirbtn");
      dirBtn.type = "button";
      dirBtn.addEventListener("click", function () { sort = { c: sort.c, dir: -sort.dir }; paint(); });
      bar.append(dirBtn);
    }
    countNote = h("p", "chart-note count-note");
    countNote.setAttribute("aria-live", "polite");
    if (hasControls || cardable) box.append(bar);
    box.append(wrap, cardsEl, moreBtn, countNote);
    paint();
    state.redraws.push(paint);
    return box;
  }

  R.table = function (b) {
    var s = section(b, "table");
    var countEl = titleCount(s, b, b.rows.length);
    var note = h("p", "chart-note totals-note", "Totals exclude unknown values");
    note.hidden = true;
    var marks = compareMarks(state.meta, state.blocks, state.at);
    var box = buildTable(b.columns, b.rows, {
      marks: marks,
      layout: b.layout, sortable: b.sortable, sortBy: b.sort_by, sortDir: b.sort_dir, totals: b.totals, totalsLabel: b.totals_label,
      filters: b.filters, search: b.search, toggles: b.toggles, rowTone: b.row_tone, now: state.now, nowDay: state.nowDay,
      onTotals: function (skipped) { note.hidden = !skipped; },
      onCount: countEl ? function (n, total) { countEl.textContent = n === total ? "(" + n + ")" : "(" + n + " of " + total + ")"; } : null
    });
    s.append(box);
    if (b.totals && b.totals.length) s.append(note);
    if (marks) s.append(compareNoteEl(marks, state.meta && state.meta.compare));
    if (b.note) s.append(h("p", "chart-note", b.note));
    return s;
  };

  R.text = function (b) {
    var s = section(b, "text"), box = h("div", "text");
    var list = null, listTag = "", para = null, m;
    function flush() { list = null; para = null; }
    b.text.split("\n").forEach(function (line) {
      var l = line.trim();
      if (l === "") { flush(); return; }
      // "1. " or "2) " (1 to 3 digits, so "2026. was a year" stays a paragraph) opens an ordered list; the digits are ignored
      if ((m = /^\d{1,3}[.)] +(\S.*)$/.exec(l)) || /^[-*] /.test(l)) {
        var tag = m ? "ol" : "ul";
        para = null;
        if (!list || listTag !== tag) { list = h(tag); listTag = tag; box.append(list); }
        list.append(inl(h("li"), m ? m[1] : l.slice(2).trim()));
      } else if (/^### +\S/.test(l)) {
        flush();
        box.append(inl(h("h4"), l.replace(/^### +/, "")));
      } else {
        list = null;
        if (!para) { para = h("p"); box.append(para); } else para.append(doc.createTextNode(" "));
        inl(para, l);
      }
    });
    s.append(box);
    return s;
  };

  // a code block: a <pre> (the kit's pre styling) with optional language label, line numbers and diff colouring
  function codePre(source, opts) {
    var pre = h("pre", "code" + (opts.lineNumbers ? " numbered" : "")), code = h("code");
    var lines = source.replace(/\n$/, "").split("\n");
    lines.forEach(function (line, i) {
      var cls = "ln";
      if (opts.language === "diff") {
        if (/^\+(?!\+\+ )/.test(line)) cls += " add";
        else if (/^-(?!-- )/.test(line)) cls += " del";
      }
      var row = h("span", cls, line);
      row.append(doc.createTextNode(i < lines.length - 1 ? "\n" : ""));
      
      code.append(row);
    });
    if (opts.lineNumbers) pre.style.setProperty("--lnw", String(lines.length).length + "ch");
    pre.append(code);
    return pre;
  }

  R.code = function (b) {
    var s = section(b, "code"), fig = h("figure", "codefig");
    if (b.language) fig.append(h("div", "lang", b.language));
    fig.append(codePre(b.code, { language: b.language, lineNumbers: b.line_numbers }));
    s.append(fig);
    if (b.caption) s.append(h("p", "chart-note", b.caption));
    return s;
  };

  R.steps = function (b) {
    var s = section(b, "steps"), ol = h("ol", "steps");
    b.items.forEach(function (it) {
      var li = h("li");
      li.append(h("b", "", it.title));
      if (it.text) li.append(inl(h("p"), it.text));
      if (it.code) li.append(codePre(it.code, { language: it.language }));
      ol.append(li);
    });
    s.append(ol);
    return s;
  };

  var CHECK_GLYPHS = { done: "✓", todo: "○", blocked: "✕", skipped: "–", decided: "✓" };
  var CHECK_TONES = { done: "good", todo: "", blocked: "bad", skipped: "muted", decided: "good" };
  R.checklist = function (b) {
    var s = section(b, "checklist"), ul = h("ul", "checklist");
    titleCount(s, b, b.items.length);
    b.items.forEach(function (it) {
      var st = it.status || "todo";
      var li = h("li", "st-" + st);
      var g = h("span", "glyph " + CHECK_TONES[st], CHECK_GLYPHS[st]);
      g.setAttribute("aria-hidden", "true");
      var body = h("div", "body");
      body.append(inl(h("span", "text"), it.text));
      if (st === "todo") body.append(h("span", "sr", " (to do)"));
      var meta = h("div", "meta"), parts = [];
      if (st !== "todo") { var stw = h("span", "st", st.charAt(0).toUpperCase() + st.slice(1)); parts.push(stw); }
      if (it.owner) parts.push(doc.createTextNode(it.owner));
      if (it.due) parts.push(doc.createTextNode("due " + fmt.date(it.due)));
      parts.forEach(function (x, j) { if (j) meta.append(doc.createTextNode(" · ")); meta.append(x); });
      if (parts.length) body.append(meta);
      li.append(g, body);
      ul.append(li);
    });
    s.append(ul);
    return s;
  };

  // before_after: one row per metric, before → after and a change chip when both are numbers
  function baPct(p) {
    var a = Math.abs(p), r = a >= 10 ? Math.round(a) : Math.round(a * 10) / 10;
    return (p < 0 ? "-" : "+") + NF.format(r) + "%";
  }
  // chip text and tone for one row: null when either side is not a number
  function baChange(it, whole) {
    if (!isNum(it.before) || !isNum(it.after)) return null;
    var type = it.format || "number", d = it.after - it.before;
    if (d === 0) return { text: "no change", tone: "none" };
    var diff = type === "percent" ? (d > 0 ? "+" : "") + NF.format(d) + " pp" : fmt.signed(type === "text" ? "number" : type, d, it.currency, whole);
    var text = diff;
    if (it.before !== 0) text += " · " + baPct(d / Math.abs(it.before) * 100);
    var tone = it.better ? ((d > 0) === (it.better === "higher") ? "good" : "bad") : "";
    return { text: text, tone: tone };
  }
  R.before_after = function (b) {
    var s = section(b, "before-after"), g = h("div", "ba");
    var cur = [];
    b.items.forEach(function (it) { if (it.format === "currency") cur.push(it.before, it.after, isNum(it.before) && isNum(it.after) ? it.after - it.before : null); });
    var whole = fmt.allWhole(cur);
    var hd = h("div", "ba-head");
    hd.append(h("span", "ba-h-label"), h("span", "ba-h-before", b.before_label || "Before"), h("span", "ba-h-after", b.after_label || "After"), h("span", "ba-h-chip"));
    g.append(hd);
    b.items.forEach(function (it) {
      var type = it.format || "number", row = h("div", "ba-row");
      var lab = h("div", "ba-label");
      lab.append(h("span", "ba-name", it.label));
      if (it.note) lab.append(h("div", "ba-note", it.note));
      var bf = h("span", "ba-before" + (isNil(it.before) ? " unknown" : ""), fmt.by(type, it.before, it.currency, whole));
      var af = h("span", "ba-after");
      af.append(h("span", "ba-arrow", "→"));
      af.append(h("span", "ba-val" + (isNil(it.after) ? " unknown" : ""), fmt.by(type, it.after, it.currency, whole)));
      row.append(lab, bf, af);
      var ch = baChange(it, whole), chip = h("span", "ba-chip" + (ch ? " " + (ch.tone || "") : ""));
      if (ch) {
        chip.append(doc.createTextNode(ch.text));
        if (ch.tone === "good" || ch.tone === "bad") chip.append(h("span", "sr", " (" + ch.tone + ")"));
      }
      row.append(chip);
      g.append(row);
    });
    s.append(g);
    return s;
  };

  // progress: a bar plus the numbers in words, so it reads in a greyscale print. value is a percent unless max is given
  R.progress = function (b) {
    var s = section(b, "progress"), ul = h("ul", "progress");
    var cur = [];
    b.items.forEach(function (it) { if (it.format === "currency" && it.max !== undefined) cur.push(it.value, it.max); });
    var whole = fmt.allWhole(cur);
    b.items.forEach(function (it) {
      var type = it.format || "number", max = it.max === undefined ? 100 : it.max;
      var tone = it.tone || "info";
      var text = it.max === undefined ? fmt.percent(it.value) : fmt.by(type, it.value, it.currency, whole) + " of " + fmt.by(type, max, it.currency, whole);
      if (it.max !== undefined && it.value > max) text += " · " + fmt.percent(it.value / max * 100);
      var li = h("li", "tone-" + tone);
      var top = h("div", "top");
      top.append(h("span", "lab", it.label), h("span", "num", text));
      var bar = h("div", "bar");
      bar.setAttribute("role", "progressbar");
      bar.setAttribute("aria-label", it.label);
      bar.setAttribute("aria-valuemin", "0");
      bar.setAttribute("aria-valuemax", String(max));
      bar.setAttribute("aria-valuenow", String(it.value));
      bar.setAttribute("aria-valuetext", text);
      var fill = h("span", "fill");
      fill.style.width = Math.max(0, Math.min(100, it.value / max * 100)) + "%";
      bar.append(fill);
      li.append(top, bar);
      if (tone !== "info") li.append(h("span", "sr", " (" + tone + ")"));
      if (it.note) li.append(h("div", "note", it.note));
      ul.append(li);
    });
    s.append(ul);
    return s;
  };

  // risk severity from the likelihood/impact pair: high+high is bad, any high or medium+medium warn, the rest neutral
  var SEVERITY = { bad: "Severe", warn: "Moderate", "": "Minor" };
  function severity(l, i) {
    if (l === "high" && i === "high") return "bad";
    if (l === "high" || i === "high" || (l === "medium" && i === "medium")) return "warn";
    return "";
  }
  function cap(w) { return w.charAt(0).toUpperCase() + w.slice(1); }
  // findings: worst first (stable), a chip per severity present, "Show M more" past limit
  var FINDING_OPEN = /^(open|in progress)$/i;
  var FINDING_DONE = /^(fixed|resolved|closed|mitigated|accepted)$/i;
  var SEV_TONE = { critical: "bad", high: "bad", medium: "warn", low: "", info: "" };
  function findingDone(it) { return !!it.status && FINDING_DONE.test(it.status); }
  // severity first, then open before resolved, spec order within each group
  function sortFindings(items) {
    return items.map(function (it, i) { return [it, i]; }).sort(function (a, b) {
      return SEVERITIES.indexOf(a[0].severity) - SEVERITIES.indexOf(b[0].severity) ||
        (findingDone(a[0]) ? 1 : 0) - (findingDone(b[0]) ? 1 : 0) || a[1] - b[1];
    }).map(function (p) { return p[0]; });
  }
  R.findings = function (b) {
    var s = section(b, "findings"), items = sortFindings(b.items);
    titleCount(s, b, items.length);
    var chips = h("div", "sev-chips");
    SEVERITIES.forEach(function (sv) {
      var n = items.filter(function (it) { return it.severity === sv && !findingDone(it); }).length;
      if (n) chips.append(h("span", "sev-chip " + SEV_TONE[sv], n + " " + sv));
    });
    var nDone = items.filter(findingDone).length;
    if (nDone) chips.append(h("span", "sev-chip", nDone + " resolved"));
    s.append(chips);
    var list = h("div", "findings"), limit = b.limit || items.length, extra = [];
    items.forEach(function (it, i) {
      var f = h("div", "finding sev-" + it.severity + (findingDone(it) ? " resolved" : ""));
      f.append(h("div", "finding-sev", cap(it.severity)));
      var body = h("div", "finding-body");
      body.append(h("b", "finding-title", it.title));
      if (it.detail) body.append(inl(h("p", "finding-detail"), it.detail));
      if (it.fix) {
        var fx = h("div", "finding-fix");
        fx.append(h("span", "fix-label", "Fix"), inl(h("span", "fix-text"), it.fix));
        body.append(fx);
      }
      if (it.ref || it.status) {
        var meta = h("div", "finding-meta");
        if (it.ref) meta.append(inl(h("span", "finding-ref"), it.ref));
        if (it.status) meta.append(h("span", "badge " + (FINDING_OPEN.test(it.status) ? "warn" : statusTone(it.status)), it.status));
        body.append(meta);
      }
      f.append(body);
      if (i >= limit) { f.hidden = true; extra.push(f); }
      list.append(f);
    });
    s.append(list);
    if (extra.length) {
      var btn = h("button", "show-all finding-more", "Show " + extra.length + " more " + (extra.length === 1 ? "finding" : "findings"));
      btn.type = "button";
      btn.setAttribute("aria-expanded", "false");
      btn.addEventListener("click", function () {
        var open = btn.getAttribute("aria-expanded") !== "true";
        extra.forEach(function (f) { f.hidden = !open; });
        btn.setAttribute("aria-expanded", open ? "true" : "false");
        btn.textContent = open ? "Show fewer findings" : "Show " + extra.length + " more " + (extra.length === 1 ? "finding" : "findings");
      });
      s.append(btn);
    }
    return s;
  };

  R.risks = function (b) {
    var s = section(b, "risks"), ul = h("ul", "risks");
    var rank = { bad: 0, warn: 1, "": 2 };
    var items = b.sort === "none" ? b.items : b.items.map(function (it, i) { return [it, i]; }).sort(function (x, y) {
      return rank[severity(x[0].likelihood, x[0].impact)] - rank[severity(y[0].likelihood, y[0].impact)] || x[1] - y[1];
    }).map(function (p) { return p[0]; });
    items.forEach(function (it) {
      var sev = severity(it.likelihood, it.impact);
      var li = h("li", "card risk " + (sev || "neutral") + (it.status && /^(mitigated|closed)$/i.test(it.status) ? " resolved" : ""));
      var head = h("div", "head");
      head.append(h("span", "badge " + sev, SEVERITY[sev]), h("b", "name", it.risk));
      li.append(head);
      var meta = h("div", "meta");
      meta.append(doc.createTextNode("Likelihood " + cap(it.likelihood) + " · Impact " + cap(it.impact)));
      if (it.owner) meta.append(doc.createTextNode(" · " + it.owner));
      if (it.status) { meta.append(doc.createTextNode(" · ")); meta.append(h("span", "badge " + statusTone(it.status), it.status)); }
      li.append(meta);
      if (it.mitigation) {
        var mt = h("div", "mitigation");
        mt.append(h("b", "", "Mitigation: "), doc.createTextNode(it.mitigation));
        li.append(mt);
      }
      ul.append(li);
    });
    s.append(ul);
    return s;
  };

  R.facts = function (b) {
    var s = section(b, "facts"), dl = h("dl", "facts");
    b.items.forEach(function (it) {
      var row = h("div", "fact");
      row.append(h("dt", "", it.label));
      var dd = h("dd", isNil(it.value) ? "unknown" : "", isNil(it.value) ? UNKNOWN : String(it.value));
      row.append(dd);
      dl.append(row);
    });
    s.append(dl);
    return s;
  };

  R.quote = function (b) {
    var s = section(b, "quote"), bq = h("blockquote", "quote" + (b.size === "pull" ? " pull" : ""));
    bq.append(h("p", "", b.text));
    if (b.attribution) bq.append(h("footer", "", "— " + b.attribution));
    s.append(bq);
    return s;
  };

  R.html = function (b) {
    var s = section(b, "html"), box = h("div", "html-block");
    box.innerHTML = b.html;
    s.append(box);
    return s;
  };

  // One matrix cell: a plain string, null (unknown) or {text, lead, tone}; a lead carries the tone's marker and an sr-only word.
  var CELL_MARK = { good: "+", warn: "!", bad: "\u2212" };
  var CELL_WORD = { good: "good: ", warn: "warning: ", bad: "bad: " };
  function matrixCell(v) {
    var dd = h("dd");
    if (v === null || v === undefined) { dd.append(h("span", "unknown", "unknown")); return dd; }
    if (typeof v === "string") return inl(dd, v);
    var tone = v.tone && CELL_MARK[v.tone] ? v.tone : "";
    if (v.lead) {
      var lead = h("b", tone);
      if (tone) lead.append(h("span", "sr", CELL_WORD[tone]), h("span", "cm", CELL_MARK[tone] + " "));
      lead.append(v.lead);
      dd.append(lead, " ");
    } else if (tone) dd.append(h("span", "sr", CELL_WORD[tone]));
    return inl(dd, v.text);
  }

  function matrix(b) {
    var n = b.options.length, mx = h("div", "matrix n" + n + (n >= 4 ? " four" : ""));
    mx.setAttribute("style", "--n:" + n + ";--rows:" + (b.criteria.length + 1));
    var labels = h("div", "mx-labels");
    labels.setAttribute("aria-hidden", "true");
    labels.append(h("div"));
    b.criteria.forEach(function (c) { labels.append(h("div", "", c.label)); });
    mx.append(labels);
    b.options.forEach(function (o, i) {
      var col = h("article", "mx-opt" + (o.recommended ? " rec" : "")), head = h("div", "mx-head");
      if (o.recommended) head.append(h("span", "mx-tag", "Recommended"));
      head.append(h("h3", "", o.name));
      if (o.description) head.append(h("p", "", o.description));
      col.append(head);
      var dl = h("dl");
      b.criteria.forEach(function (c) {
        var row = h("div");
        row.append(h("dt", "", c.label), matrixCell(c.values[i]));
        dl.append(row);
      });
      col.append(dl);
      mx.append(col);
    });
    return mx;
  }

  R.comparison = function (b) {
    var s = section(b, "comparison"), g = b.criteria ? matrix(b) : h("div", "options");
    if (!b.criteria) b.options.forEach(function (o) {
      var c = h("article", "card opt" + (o.recommended ? " rec" : ""));
      if (o.recommended) c.append(h("span", "badge good", "Recommended"));
      c.append(h("h3", "", o.name));
      if (o.description) c.append(h("p", "", o.description));
      [["Pros", "pros", o.pros], ["Cons", "cons", o.cons]].forEach(function (g2) {
        if (!g2[2] || !g2[2].length) return;
        c.append(h("h4", "", g2[0]));
        var ul = h("ul", g2[1]);
        g2[2].forEach(function (t) { ul.append(h("li", "", t)); });
        c.append(ul);
      });
      if (o.effort) { c.append(h("h4", "", "Effort")); c.append(h("p", "", o.effort)); }
      g.append(c);
    });
    s.append(g);
    if (b.recommendation) {
      var r = h("div", "card reco");
      r.append(h("b", "", "Recommendation"), inl(h("p"), b.recommendation));
      s.append(r);
    }
    return s;
  };

  R.timeline = function (b) {
    var spine = b.items.some(function (it) { return isObj(it) && (it.phase !== undefined || it.state !== undefined); });
    var s = section(b, "timeline"), ol = h("ol", spine ? "timeline spine" : "timeline");
    if (spine) {
      var lastPhase;
      b.items.forEach(function (it, i) {
        if (it.phase !== undefined && (i === 0 || it.phase !== lastPhase)) {
          var ph = h("li", "phase-row");
          ph.append(h("span", "phase", it.phase));
          ol.append(ph);
        }
        lastPhase = it.phase;
        var st = it.state || "done";
        var li = h("li", st !== "done" ? st : (it.tone && it.tone !== "info" ? it.tone : ""));
        var when = h("div", "when", fmt.date(it.date));
        if (st === "now") {
          var today = state.specDay && String(it.date).slice(0, 10) === state.specDay;
          when.append(h("span", "now-word", today ? "today" : "now"));
        }
        var what = h("div", "what");
        if (st !== "done") what.append(h("span", "sr", st === "now" ? "Now: " : "Planned: "));
        what.append(h("b", "", it.title));
        if (it.text) what.append(inl(h("div"), it.text));
        li.append(when, what);
        ol.append(li);
      });
      s.append(ol);
      return s;
    }
    b.items.forEach(function (it) {
      var li = h("li", it.tone && it.tone !== "info" ? it.tone : "");
      li.append(h("div", "when", fmt.date(it.date)), h("b", "", it.title));
      if (it.text) li.append(inl(h("div"), it.text));
      ol.append(li);
    });
    s.append(ol);
    return s;
  };

  // "View full size" under an image. A web image opens as is; a data URI cannot be navigated to from the sandbox,
  // so it is decoded into a blob and that object URL is opened.
  function viewFull(src) {
    var a = h("a", "view-full", "View full size");
    a.target = "_blank"; a.rel = "noopener";
    var m = /^data:(image\/[a-z]+);base64,(.*)$/.exec(src);
    if (!m) { a.href = src; return a; }
    a.href = "#";
    a.addEventListener("click", function (e) {
      e.preventDefault();
      try {
        var bin = global.atob(m[2]), bytes = new Uint8Array(bin.length);
        for (var i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
        var url = global.URL.createObjectURL(new global.Blob([bytes], { type: m[1] }));
        global.open(url, "_blank", "noopener");
      } catch (err) { /* nothing to open */ }
    });
    return a;
  }

  R.image = function (b) {
    var s = section(b, "image");
    var list = b.images || [{ src: b.src, alt: b.alt }];
    var wrap = h("div", "images images-" + (b.width || "full") + (b.width === "breakout" ? " breakout" : "") + (list.length > 1 ? " gallery" : ""));
    list.forEach(function (it) {
      var fig = h("figure", "card figure");
      var img = h("img");
      img.src = it.src; img.alt = it.alt; img.loading = "eager";
      fig.append(img);
      var cap = h("figcaption", "chart-note has-full");
      if (it.caption) cap.append(h("span", "", it.caption));
      cap.append(viewFull(it.src));
      fig.append(cap);
      wrap.append(fig);
    });
    s.append(wrap);
    if (b.caption) s.append(h("p", "chart-note", b.caption));
    return s;
  };

  R.sources = function (b) {
    var s = h("footer", "block block-sources sources");
    s.append(h("h2", "", b.title || "Sources"));
    var ol = h("ol");
    b.items.forEach(function (it) {
      var li = h("li");
      if (it.url) {
        var a = h("a", "", it.label);
        a.href = it.url; a.target = "_blank"; a.rel = "noopener";
        li.append(a);
      } else li.append(doc.createTextNode(it.label));
      if (it.note) li.append(h("span", "muted", " — " + it.note));
      ol.append(li);
    });
    s.append(ol);
    return s;
  };

  // ---- diagram zoom: natural size when the fit would shrink it too far, and a full-screen overlay ----
  var DIAGRAM_MIN_SCALE = 0.6; // below this the diagram keeps its natural size and scrolls
  var ZOOM_MIN = 0.5, ZOOM_MAX = 4, ZOOM_HI = 2, ZOOM_STEP = 1.5;
  var overlay = null;
  function svgNaturalWidth(svg) {
    var vb = svg.viewBox && svg.viewBox.baseVal;
    if (vb && vb.width > 0) return vb.width;
    var m = /([\d.]+)px/.exec(svg.style.maxWidth || "");
    return m ? parseFloat(m[1]) : svg.getBoundingClientRect().width;
  }
  function svgNaturalHeight(svg) {
    var vb = svg.viewBox && svg.viewBox.baseVal;
    return vb && vb.height > 0 ? vb.height : svg.getBoundingClientRect().height;
  }
  // Measure how far the page fit shrank the diagram; below the minimum, switch to natural size in the scroll box.
  function diagramFit(card) {
    var svg = card.querySelector("svg");
    if (!svg || card.clientWidth === 0) return; // hidden (collapsed, other tab): measured when it shows
    card.classList.remove("natural", "more");
    var nat = svgNaturalWidth(svg);
    if (!(nat > 0)) return;
    var shown = svg.getBoundingClientRect().width;
    if (!isPrint() && shown / nat < DIAGRAM_MIN_SCALE) {
      svg.style.setProperty("--nat", nat + "px");
      card.classList.add("natural");
    }
    diagramEdges(card);
  }
  function diagramEdges(card) {
    card.classList.toggle("more", card.scrollWidth - card.clientWidth - card.scrollLeft > 1);
  }
  function diagramFailed(card, frame) {
    card.removeAttribute("role");
    card.removeAttribute("tabindex");
    card.removeAttribute("aria-label");
    card.classList.remove("natural", "more", "zoomable");
    var g = frame.querySelector(".diagram-expand");
    if (g) g.remove();
  }
  function diagramReady(card, frame, pre, title) {
    if (!card.querySelector("svg")) return;
    if (!card.hasAttribute("data-wired")) {
      card.setAttribute("data-wired", "");
      var lastW = -1;
      var fit = function () {
        var w = card.clientWidth;
        if (w === lastW) return;
        lastW = w;
        diagramFit(card);
      };
      if (typeof global.ResizeObserver === "function") new global.ResizeObserver(fit).observe(card);
      card.addEventListener("scroll", function () { diagramEdges(card); });
      card.addEventListener("click", function () { if (card.classList.contains("zoomable")) openDiagram(card, title); });
      card.addEventListener("keydown", function (e) {
        if ((e.key === "Enter" || e.key === " ") && e.target === card && card.classList.contains("zoomable")) { e.preventDefault(); openDiagram(card, title); }
      });
    }
    diagramFit(card);
    if (isPrint()) return;
    card.classList.add("zoomable");
    card.setAttribute("role", "button");
    card.setAttribute("tabindex", "0");
    card.setAttribute("aria-label", "Open diagram full screen");
    if (!frame.querySelector(".diagram-expand")) {
      var g = h("span", "diagram-expand");
      g.setAttribute("aria-hidden", "true");
      frame.append(g);
    }
  }
  function openDiagram(trigger, title) {
    if (overlay) return;
    var src = trigger.querySelector("svg");
    if (!src) return;
    var svg = src.cloneNode(true);
    svg.removeAttribute("width");
    svg.removeAttribute("height");
    svg.style.cssText = "";
    var nat = svgNaturalWidth(src), natH = svgNaturalHeight(src);
    var ov = h("div", "diagram-overlay");
    ov.setAttribute("role", "dialog");
    ov.setAttribute("aria-modal", "true");
    ov.setAttribute("aria-label", title || "Diagram");
    var bar = h("div", "diagram-bar"), scroller = h("div", "diagram-scroll");
    scroller.tabIndex = -1;
    function btn(label, text, aria) {
      var x = h("button", "diagram-btn", text);
      x.type = "button";
      x.setAttribute("aria-label", aria || label);
      bar.append(x);
      return x;
    }
    var out = btn("Zoom out", "\u2212"), inn = btn("Zoom in", "+"), fitB = btn("Fit", "Fit"), close = btn("Close", "Close");
    var level = h("span", "diagram-level");
    level.setAttribute("aria-live", "polite");
    bar.insertBefore(level, fitB);
    scroller.append(svg);
    ov.append(bar, scroller);
    // The level is a multiple of the natural size (100% = natural width). Fit is the level that
    // puts the whole diagram in the scroll box; the range is [min(fit, 0.5), max(4 x fit, 2)].
    var z = 1, atFit = true;
    function base() {
      var cw = scroller.clientWidth - 24, ch = scroller.clientHeight - 24;
      return Math.max(0.01, Math.min(cw / nat, ch / natH));
    }
    function apply(nz, keep) {
      var f = base(), lo = Math.min(f, ZOOM_MIN), hi = Math.max(ZOOM_MAX * f, ZOOM_HI);
      nz = Math.max(lo, Math.min(hi, nz));
      var ow = svg.getBoundingClientRect().width || 1;
      var cx = (scroller.scrollLeft + scroller.clientWidth / 2) / Math.max(ow, scroller.scrollWidth), cy = (scroller.scrollTop + scroller.clientHeight / 2) / Math.max(svg.getBoundingClientRect().height || 1, scroller.scrollHeight);
      z = nz;
      atFit = Math.abs(z - f) < 1e-6;
      svg.style.width = Math.round(nat * z) + "px";
      svg.style.maxWidth = "none";
      svg.style.height = "auto";
      level.textContent = Math.round(z * 100) + "%";
      out.disabled = z <= lo + 1e-6;
      inn.disabled = z >= hi - 1e-6;
      if (keep) {
        scroller.scrollLeft = cx * scroller.scrollWidth - scroller.clientWidth / 2;
        scroller.scrollTop = cy * scroller.scrollHeight - scroller.clientHeight / 2;
      }
    }
    out.addEventListener("click", function () { apply(z / ZOOM_STEP, true); });
    inn.addEventListener("click", function () { apply(z * ZOOM_STEP, true); });
    fitB.addEventListener("click", function () { apply(base(), false); scroller.scrollLeft = 0; scroller.scrollTop = 0; });
    var inertEls = [], prevOverflow = doc.documentElement.style.overflow, prevBody = doc.body.style.overflow;
    function onKey(e) {
      if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); shut(); return; }
      if (e.key !== "Tab") return;
      var els = Array.prototype.filter.call(bar.querySelectorAll("button"), function (x) { return !x.disabled; });
      if (!els.length) return;
      var first = els[0], last = els[els.length - 1], a = doc.activeElement;
      if (e.shiftKey && (a === first || !ov.contains(a))) { e.preventDefault(); last.focus(); }
      else if (!e.shiftKey && (a === last || !ov.contains(a))) { e.preventDefault(); first.focus(); }
    }
    function onResize() { apply(atFit ? base() : z, true); }
    function shut() {
      doc.removeEventListener("keydown", onKey, true);
      global.removeEventListener("resize", onResize);
      ov.remove();
      overlay = null;
      doc.documentElement.style.overflow = prevOverflow;
      doc.body.style.overflow = prevBody;
      inertEls.forEach(function (x) { x.removeAttribute("inert"); });
      trigger.focus();
    }
    close.addEventListener("click", shut);
    doc.body.append(ov);
    overlay = ov;
    doc.documentElement.style.overflow = "hidden";
    doc.body.style.overflow = "hidden";
    Array.prototype.forEach.call(doc.body.children, function (x) {
      if (x !== ov && x.tagName !== "SCRIPT" && !x.hasAttribute("inert")) { x.setAttribute("inert", ""); inertEls.push(x); }
    });
    doc.addEventListener("keydown", onKey, true);
    global.addEventListener("resize", onResize);
    // a diagram that was shrunk past the minimum on the page opens at its natural size
    // opens at natural size when the page shrank it past the minimum (the same rule as the page), else at fit
    var f0 = base();
    apply(f0 < DIAGRAM_MIN_SCALE ? 1 : f0, false);
    close.focus();
  }

  var mermaidSeq = 0, mermaidChain = Promise.resolve();
  // Mermaid keeps global state while it lays out a diagram: run one at a time. A printed page waits for
  // the fonts first, so labels are measured with the face they print in.
  function queueMermaid(fn) {
    var run = function () { return isPrint() && doc.fonts && doc.fonts.ready ? doc.fonts.ready.then(fn, fn) : fn(); };
    mermaidChain = mermaidChain.then(run, run);
    return mermaidChain;
  }

  R.mermaid = function (b) {
    var s = section(b, "mermaid"), card = h("div", "card diagram");
    var pre = h("pre", "mermaid", b.source);
    card.append(pre);
    var frame = h("div", "diagram-frame" + (b.width === "breakout" ? " breakout" : ""));
    frame.append(card);
    s.append(frame);
    if (b.caption) s.append(h("p", "chart-note", b.caption));
    var note = h("p", "chart-note", "Mermaid needs internet access to load; the diagram source is shown instead.");
    note.hidden = true;
    s.append(note);
    var lib = null;
    function paint() {
      return queueMermaid(function () {
        lib.initialize({
          startOnLoad: false, securityLevel: "strict", theme: "base", suppressErrorRendering: true,
          themeVariables: {
            darkMode: isDark(), background: cssVar("--bg"), fontFamily: cssVar("--font"),
            primaryColor: cssVar("--card"), primaryTextColor: cssVar("--fg"), primaryBorderColor: cssVar("--muted"),
            secondaryColor: cssVar("--card"), tertiaryColor: cssVar("--bg"),
            lineColor: cssVar("--muted"), textColor: cssVar("--fg"), edgeLabelBackground: cssVar("--bg"), noteBkgColor: cssVar("--card"), noteTextColor: cssVar("--fg"),
            actorBkg: cssVar("--card"), actorBorder: cssVar("--muted"), actorTextColor: cssVar("--fg"), signalColor: cssVar("--muted"), signalTextColor: cssVar("--fg")
          }
        });
        // each diagram renders on its own id, one at a time, so a failure cannot draw into the next one's container
        var id = "kit-mmd-" + (++mermaidSeq);
        return Promise.resolve().then(function () { return lib.render(id, b.source); }).then(function (r) {
          pre.innerHTML = r.svg;
          pre.classList.remove("plain");
          pre.setAttribute("data-processed", "true");
          note.hidden = true;
          if (r.bindFunctions) r.bindFunctions(pre);
          diagramReady(card, frame, pre, b.title);
        }).catch(function (e) {
          diagramFailed(card, frame);
          pre.textContent = b.source;
          pre.removeAttribute("data-processed");
          pre.classList.add("plain");
          note.textContent = "Mermaid could not render this diagram (" + (e && e.message ? e.message : e) + "); the source is shown instead.";
          note.hidden = false;
        }).then(function () {
          // Mermaid leaves its scratch element (and, on a parse error, an error SVG) in the body
          [id, "d" + id].forEach(function (x) { var el = doc.getElementById(x); if (el && el.parentNode && !pre.contains(el)) el.parentNode.removeChild(el); });
        });
      });
    }
    state.work.push(loadLib("mermaid").then(function (m) {
      lib = m;
      state.redraws.push(paint);
      return paint();
    }, function () {
      pre.classList.add("plain");
      note.hidden = false;
    }));
    return s;
  };

  // ---- chart helpers ----
  var NARROW_MQ = "(max-width: 600px)";
  var MANY_LABELS = 8;
  var LONG_LABEL = 12; // a phone-width bar chart with a longer label draws horizontal so no label is skipped
  var VALUES_DEFAULT_MAX = 12; // a single-series bar chart with this many points or fewer prints its values by default
  function isNarrow() { return !isPrint() && !!(global.matchMedia && global.matchMedia(NARROW_MQ).matches); }
  // Bars go horizontal when asked to, or when a phone-width chart has too many categories to label.
  function isHorizontal(b) {
    if (b.chart !== "bar" && b.chart !== "stacked_bar") return false;
    if (typeof b.horizontal === "boolean") return b.horizontal;
    return isNarrow() && (b.labels.length > MANY_LABELS || b.labels.some(function (l) { return String(l).length > LONG_LABEL; }));
  }
  // "2026-11-24" -> "Nov 24" in the viewer's locale; the year is added when the labels span years.
  function dateFormatter(labels, opts) {
    var years = {};
    labels.forEach(function (l) { years[l.slice(0, 4)] = 1; });
    var o = { month: "short", day: "numeric", timeZone: "UTC" };
    if (Object.keys(years).length > 1) o.year = "2-digit";
    if (opts) Object.keys(opts).forEach(function (k) { o[k] = opts[k]; });
    var f = new Intl.DateTimeFormat(undefined, o);
    return function (l) { var m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(l); return f.format(new Date(Date.UTC(+m[1], +m[2] - 1, +m[3]))); };
  }
  // "#rrggbb" plus an alpha; any other colour string is used as is
  function withAlpha(col, a) {
    var m = /^#([0-9a-f]{6})$/i.exec(col);
    return m ? "#" + m[1] + ("0" + Math.round(a * 255).toString(16)).slice(-2) : col;
  }
  function wrapLabel(s, n) {
    var lines = [], cur = "";
    String(s).split(/\s+/).forEach(function (w) {
      if (cur && (cur + " " + w).length > n) { lines.push(cur); cur = w; } else cur = cur ? cur + " " + w : w;
    });
    if (cur) lines.push(cur);
    return lines.length ? lines : [String(s)];
  }
  // A null bar is unknown, not small: draw a dashed, hatched stub on the baseline and label it.
  function nullBarPlugin(horiz, stacked, colors, muted) {
    return {
      id: "kitNoData",
      afterDatasetsDraw: function (chart) {
        var ctx = chart.ctx, vs = chart.scales[horiz ? "x" : "y"], zero = vs.getPixelForValue(0), len = 16;
        chart.data.datasets.forEach(function (ds, di) {
          if (!chart.isDatasetVisible(di)) return;
          var meta = chart.getDatasetMeta(di);
          ds.data.forEach(function (v, i) {
            if (v !== null && v !== undefined) return;
            if (stacked && chart.data.datasets.some(function (o, oi) { return chart.isDatasetVisible(oi) && o.data[i] !== null && o.data[i] !== undefined; })) return;
            var el = meta.data[i];
            if (!el) return;
            var p = el.getProps(["x", "y", "width", "height"], true);
            var thick = horiz ? p.height : p.width, mid = horiz ? p.y : p.x;
            if (!isFinite(thick) || !isFinite(mid) || thick <= 0) return;
            var x = horiz ? zero : mid - thick / 2, y = horiz ? mid - thick / 2 : zero - len;
            var w = horiz ? len : thick, hh = horiz ? thick : len;
            ctx.save();
            ctx.beginPath(); ctx.rect(x, y, w, hh); ctx.clip();
            ctx.strokeStyle = colors[di % colors.length]; ctx.globalAlpha = 0.5; ctx.lineWidth = 1;
            ctx.beginPath();
            for (var k = -hh; k < w + hh; k += 5) { ctx.moveTo(x + k, y + hh); ctx.lineTo(x + k + hh, y); }
            ctx.stroke();
            ctx.restore();
            ctx.save();
            ctx.globalAlpha = 1; ctx.strokeStyle = colors[di % colors.length]; ctx.lineWidth = 1.5; ctx.setLineDash([3, 2]);
            ctx.strokeRect(x + 0.75, y + 0.75, w - 1.5, hh - 1.5);
            ctx.restore();
            ctx.save();
            ctx.fillStyle = muted; ctx.font = "11px " + cssVar("--font"); ctx.textBaseline = "middle";
            if (horiz) { ctx.textAlign = "left"; ctx.fillText("no data", x + w + 6, mid); }
            else if (ctx.measureText("no data").width <= thick + 6) { ctx.textAlign = "center"; ctx.fillText("no data", mid, y - 8); }
            ctx.restore();
          });
        });
      }
    };
  }

  // Value labels: each value printed on its bar (above or beside it), inside a stacked segment or a doughnut slice.
  // A label that does not fit its slot is skipped rather than overlapped.
  function valueLabelPlugin(kind, horiz, text, fg, bg) {
    return {
      id: "kitValues",
      afterDatasetsDraw: function (chart) {
        var ctx = chart.ctx, font = "11px " + cssVar("--font");
        ctx.save();
        ctx.font = font; ctx.fillStyle = fg; ctx.strokeStyle = bg; ctx.lineJoin = "round"; ctx.lineWidth = 3;
        var single = chart.data.datasets.length === 1;
        chart.data.datasets.forEach(function (ds, di) {
          if (!chart.isDatasetVisible(di)) return;
          var meta = chart.getDatasetMeta(di);
          ds.data.forEach(function (v, i) {
            if (v === null || v === undefined) return;
            var el = meta.data[i];
            if (!el) return;
            var t = text(v), w = ctx.measureText(t).width;
            var p = el.getProps(kind === "doughnut" ? ["x", "y", "startAngle", "endAngle", "innerRadius", "outerRadius"] : ["x", "y", "base", "width", "height"]);
            var x, y, fit = true, inside = false;
            if (kind === "doughnut") {
              var a = (p.startAngle + p.endAngle) / 2, r = (p.innerRadius + p.outerRadius) / 2;
              x = p.x + Math.cos(a) * r; y = p.y + Math.sin(a) * r;
              fit = (p.endAngle - p.startAngle) * r >= w + 4 && p.outerRadius - p.innerRadius >= 14;
              inside = true;
              ctx.textAlign = "center"; ctx.textBaseline = "middle";
            } else if (!isFinite(p.x) || !isFinite(p.y)) return;
            else if (kind === "stacked") {
              inside = true;
              ctx.textAlign = "center"; ctx.textBaseline = "middle";
              if (horiz) { x = (p.x + p.base) / 2; y = p.y; fit = Math.abs(p.x - p.base) >= w + 6 && p.height >= 12; }
              else { x = p.x; y = (p.y + p.base) / 2; fit = p.width >= w + 6 && Math.abs(p.y - p.base) >= 14; }
            } else if (horiz) {
              x = p.x + 5; y = p.y; ctx.textAlign = "left"; ctx.textBaseline = "middle";
              fit = x + w <= chart.width;
            } else {
              x = p.x; y = p.y - 5; ctx.textAlign = "center"; ctx.textBaseline = "bottom";
              var slot = single && meta.data.length > 1 ? Math.abs(meta.data[1].x - meta.data[0].x) : p.width + 6;
              fit = w <= slot - 2 && y - 11 >= 0;
            }
            if (!fit) return;
            if (inside) ctx.strokeText(t, x, y);
            ctx.fillText(t, x, y);
          });
        });
        ctx.restore();
      }
    };
  }

  // The ranked-bars chart: one series drawn as HTML rows (label, track, value), no Chart.js, so it needs no CDN
  // and prints as is. The fill is value / the series max; null is "unknown" with no fill.
  function barsList(b) {
    var se = b.series[0], type = b.format || "number";
    var nums = se.values.filter(isNum), max = nums.length ? Math.max.apply(null, nums) : 0;
    var whole = type === "currency" ? fmt.allWhole(se.values) : false;
    var ul = h("ul", "bars");
    se.values.forEach(function (v, i) {
      var li = h("li", "bar-row" + (isNum(v) ? "" : " none")), name = String(b.labels[i]);
      var text = !isNum(v) ? UNKNOWN : type === "number" && b.unit ? fmt.withUnit(v, b.unit) : fmt.by(type, v, b.currency, whole) + (b.unit && !pctUnit(b.unit) ? " " + b.unit : "");
      var track = h("span", "track"), fill = h("span", "fill");
      fill.style.width = isNum(v) && max > 0 ? Math.min(100, v / max * 100) + "%" : "0";
      track.append(fill);
      li.append(h("span", "lab", name), track, h("span", "num", text));
      li.setAttribute("aria-label", name + ": " + text);
      ul.append(li);
    });
    return ul;
  }

  R.chart = function (b) {
    var s = section(b, "chart"), card = h("div", "card");
    if (b.chart === "bars") {
      card.append(barsList(b));
      s.append(card);
      if (b.note) s.append(h("p", "chart-note", b.note));
      (b.excluded || []).forEach(function (t) { s.append(h("p", "chart-note excluded", "Excluded: " + t)); });
      return s;
    }
    var box = h("div", "chart-box"), cv = h("canvas");
    cv.setAttribute("role", "img");
    cv.setAttribute("aria-label", b.title || "Chart");
    box.append(cv);
    card.append(box);
    var legend = null;
    if (b.chart === "doughnut") {
      // an HTML legend: Name  value · share%, so a slice is readable without hover; it wraps and prints
      legend = h("ul", "dough-legend");
      var total = b.series[0].values.reduce(function (a, v) { return a + v; }, 0);
      b.labels.forEach(function (l, j) {
        var v = b.series[0].values[j], li = h("li"), sw = h("span", "sw");
        sw.style.background = "var(--c" + (j % 6 + 1) + ")";
        li.append(sw, h("span", "nm", String(l)), h("span", "vl", fmt.withUnit(v, b.unit) + " \u00b7 " + (total > 0 ? v / total * 100 : 0).toFixed(1) + "%"));
        legend.append(li);
      });
      card.append(legend);
    }
    s.append(card);
    if (b.note) s.append(h("p", "chart-note", b.note));
    (b.excluded || []).forEach(function (t) { s.append(h("p", "chart-note excluded", "Excluded: " + t)); });
    var chart = null, painted = false; // only the first draw animates: a repaint (scheme, breakpoint, resize) is instant
    function paint(Chart) {
      if (chart) chart.destroy();
      var pal = [1, 2, 3, 4, 5, 6].map(function (i) { return cssVar("--c" + i); });
      var line = cssVar("--line"), muted = cssVar("--muted"), fg = cssVar("--fg"), cardBg = cssVar("--card");
      Chart.defaults.color = muted;
      Chart.defaults.borderColor = line;
      Chart.defaults.font.family = cssVar("--font");
      var unit = b.unit ? " " + b.unit : "";
      var dough = b.chart === "doughnut";
      var scatter = b.chart === "scatter", area = b.chart === "area";
      var type = b.chart === "stacked_bar" ? "bar" : area ? "line" : b.chart;
      var stackedArea = area && b.series.length > 1;
      var datasets = b.series.map(function (se, i) {
        var col = pal[i % pal.length];
        if (scatter) return { label: se.name, data: se.values.map(function (v, j) { return v === null ? null : { x: se.x[j], y: v }; }).filter(function (p) { return p !== null; }),
          borderColor: col, backgroundColor: col, pointRadius: 4, pointHoverRadius: 6 };
        if (dough) return { label: se.name, data: se.values, backgroundColor: b.labels.map(function (_, j) { return pal[j % pal.length]; }), borderColor: cardBg, borderWidth: 2 };
        var ds = { label: se.name, data: se.values, borderColor: col, backgroundColor: col, tension: 0.25, borderWidth: 2, pointRadius: 2, spanGaps: false };
        // a point between two gaps would otherwise vanish: make it visible
        if (area) {
          ds.fill = stackedArea && i > 0 ? "-1" : "origin";
          ds.backgroundColor = withAlpha(col, stackedArea ? 0.55 : 0.2);
        }
        if (type === "line") ds.pointRadius = function (c) {
          var d = c.dataset.data, i = c.dataIndex;
          return (i === 0 || d[i - 1] === null) && (i === d.length - 1 || d[i + 1] === null) ? 4 : 2;
        };
        return ds;
      });
      var horiz = isHorizontal(b), isDate = !dough && !scatter && b.x_axis === "date";
      var shortDate = isDate ? dateFormatter(b.labels) : null, longDate = isDate ? dateFormatter(b.labels, { weekday: "short", year: "numeric" }) : null;
      var shown = scatter ? [] : isDate ? b.labels.map(shortDate) : b.labels;
      var stacked = b.chart === "stacked_bar" || stackedArea;
      // a horizontal chart needs a row per category, so its box grows with the data
      if (horiz) {
        var rows = shown.reduce(function (n, l) { return n + Math.max(1, wrapLabel(l, 18).length) * 14 + (stacked ? 12 : b.series.length * 16); }, 0);
        box.style.height = Math.max(260, rows + 56 + (b.series.length > 1 ? 36 : 0)) + "px";
      } else box.style.height = "";
      function axisTitle(label, withUnit) {
        var t = [label, withUnit && b.unit ? "(" + b.unit + ")" : ""].filter(Boolean).join(" ");
        return t ? { display: true, text: t, color: muted } : { display: false };
      }
      var options = {
        responsive: true, maintainAspectRatio: false,
        // printing (PDF export passes ?print=1) and reduced motion must not draw a chart in steps, or a capture
        // taken mid-animation shows it half drawn
        animation: painted || isPrint() || reducedMotion() ? false : undefined,
        plugins: {
          legend: { display: !dough && b.series.length > 1, position: "bottom", labels: { color: fg, usePointStyle: true, boxWidth: 8, boxHeight: 8 } },
          tooltip: { callbacks: {
            title: function (items) { return scatter ? "" : isDate && items.length ? longDate(b.labels[items[0].dataIndex]) : items.length ? items[0].label : ""; },
            label: function (c) {
              var name = dough ? c.label : c.dataset.label;
              if (c.raw === null || c.raw === undefined) return name + ": no data";
              var v = c.parsed && typeof c.parsed === "object" ? (horiz ? c.parsed.x : c.parsed.y) : c.parsed;
              if (scatter) return name + ": (" + fmt.number(c.parsed.x) + ", " + fmt.withUnit(v, b.unit) + ")";
              return name + ": " + fmt.withUnit(v, b.unit);
            } } }
        }
      };
      var plugins = [];
      if (scatter) {
        var lin = function (title) { return { type: "linear", grid: { color: line }, ticks: { color: muted, maxRotation: 0, callback: function (v) { return fmt.number(v); } }, title: title }; };
        options.scales = { x: lin(axisTitle(b.x_label, false)), y: lin(axisTitle(b.y_label, true)) };
        options.interaction = { mode: "nearest", intersect: true };
      } else if (!dough) {
        // category axis: never rotated; thinned (line/date) or fully shown (horizontal) instead
        var cat = { stacked: stacked, grid: { color: line }, title: axisTitle(b.x_label, false),
          ticks: { color: muted, minRotation: 0, maxRotation: 0, autoSkip: !horiz, autoSkipPadding: 14 } };
        if (horiz) cat.ticks.callback = function (v) { return wrapLabel(shown[v], 18); };
        var val = { stacked: stacked, beginAtZero: type === "bar" || area, grid: { color: line }, ticks: { color: muted, maxRotation: 0, callback: function (v) { return fmt.number(v); } }, title: axisTitle(b.y_label, true) };
        options.scales = horiz ? { x: val, y: cat } : { x: cat, y: val };
        if (horiz) options.indexAxis = "y";
        // hover anywhere in a category, so a null (no bar) still gets a "no data" tooltip
        options.interaction = { mode: "index", intersect: false, axis: horiz ? "y" : "x" };
        if (type === "bar") plugins.push(nullBarPlugin(horiz, stacked, pal, muted));
      } else options.cutout = "60%";
      var showValues = typeof b.values === "boolean" ? b.values : b.chart === "bar" && b.series.length === 1 && b.labels.length <= VALUES_DEFAULT_MAX;
      if (showValues && !scatter && !area && b.chart !== "line") {
        var vtext = function (v) { return pctUnit(b.unit) ? fmt.percent(v) : fmt.number(v); };
        plugins.push(valueLabelPlugin(dough ? "doughnut" : stacked ? "stacked" : "bar", horiz, vtext, fg, cssVar("--bg")));
        // headroom so the label above (or beside) the longest bar stays inside the plot
        if (!dough && !stacked) options.scales[horiz ? "x" : "y"].grace = horiz ? "12%" : "10%";
      }
      // Chrome prints a canvas as an opaque image, so transparent pixels turn white in a PDF: a dark-brand page fills its own background in.
      if (doc.documentElement.hasAttribute("data-dark")) plugins.push({ id: "cardBg", beforeDraw: function (c) {
        var x = c.ctx; x.save(); x.globalCompositeOperation = "destination-over"; x.fillStyle = cardBg; x.fillRect(0, 0, c.width, c.height); x.restore();
      } });
      chart = new Chart(cv, { type: type, data: { labels: shown, datasets: datasets }, options: options, plugins: plugins });
      painted = true;
    }
    state.work.push(loadLib("chart").then(function (Chart) {
      paint(Chart);
      state.redraws.push(function () { paint(Chart); });
      state.resizers.push(function () { if (chart) chart.resize(); });
    }, function () {
      box.remove();
      card.append(h("p", "muted", "Charts need internet access to load Chart.js; the numbers are shown as a table instead."));
      if (b.chart === "scatter") {
        var srows = [];
        b.series.forEach(function (se) { se.values.forEach(function (v, j) { srows.push({ s: se.name, x: se.x[j], y: v }); }); });
        card.append(buildTable([{ key: "s", label: "Series", type: "text" }, { key: "x", label: b.x_label || "x", type: "number" },
          { key: "y", label: b.y_label || (b.unit ? "y (" + b.unit + ")" : "y"), type: pctUnit(b.unit) ? "percent" : "number" }], srows, { sortable: false, layout: "table" }));
        return;
      }
      var cols = [{ key: "label", label: b.x_label || "Label", type: "text" }].concat(b.series.map(function (se, i) {
        return { key: "s" + i, label: se.name + (pctUnit(b.unit) ? (b.unit.slice(1).trim() ? " (" + b.unit.slice(1).trim() + ")" : "") : b.unit ? " (" + b.unit + ")" : ""), type: pctUnit(b.unit) ? "percent" : "number" };
      }));
      var rows = b.labels.map(function (l, j) {
        var r = { label: l };
        b.series.forEach(function (se, i) { r["s" + i] = se.values[j]; });
        return r;
      });
      card.append(buildTable(cols, rows, { sortable: false, layout: "table" }));
    }));
    return s;
  };

  // ---- page ----
  // How old a snapshot is at `now` (ms): the age text for the meta line and, when stale_after is set and the
  // age is past it, the banner text. Pure so a test can inject the clock; render passes Date.now(), the one
  // place the viewer's clock is used. Only a datetime date has an age.
  function freshness(spec, now) {
    var out = { age: null, stale: null };
    if (!isObj(spec) || typeof spec.date !== "string" || !isDateTime(spec.date) || typeof now !== "number") return out;
    var ms = now - Date.parse(spec.date), a = relativeText(spec.date, now);
    if (ms < 0 || a === null) return out;
    out.age = a === "just now" ? a : a + " ago";
    var m = typeof spec.stale_after === "string" ? STALE_RE.exec(spec.stale_after) : null;
    if (m && ms > parseInt(spec.stale_after, 10) * (m[1] === "h" ? 3600000 : 86400000))
      out.stale = "This snapshot is " + a + " old. It is expected every " + spec.stale_after + ".";
    return out;
  }

  // A timestamp as "Dec 9, 2026, 07:33" (long) or "Dec 9, 07:33" in the viewer's zone; UTC when asked.
  // A date-only value has no time of day and keeps the date format.
  function stamp(iso, long, utc) {
    if (!isDateTime(iso)) return fmt.date(iso);
    var o = { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", hourCycle: "h23" };
    if (long) o.year = "numeric";
    if (utc) o.timeZone = "UTC";
    return new Intl.DateTimeFormat("en-US", o).format(new Date(Date.parse(iso)));
  }
  // The same instant twice: a local span for the screen and a UTC span for print (kit.css swaps them), so a PDF
  // reads the same wherever it is made. ?print=1 renders the UTC span only.
  function when(parent, iso, long) {
    if (!isDateTime(iso)) { parent.append(doc.createTextNode(stamp(iso, long))); return; }
    var pr = isPrint();
    if (!pr) parent.append(h("span", "t-local", stamp(iso, long)));
    parent.append(h("span", pr ? "t-utc show" : "t-utc", stamp(iso, long, true) + " UTC"));
  }

  // The ask chip: a link in the header to a decisions box that sits below the top. Pure: render adds the rule that
  // a branded page and print show none. null when there is nothing to say.
  function askChip(spec) {
    if (!isObj(spec) || !Array.isArray(spec.blocks)) return null;
    var idx = -1;
    spec.blocks.some(function (b, i) {
      if (!isObj(b) || b.type !== "decisions" || !Array.isArray(b.items)) return false;
      idx = i;
      return true;
    });
    if (idx < 0 || validateBlock(spec.blocks[idx]).length) return null;
    var n = openDecisions(spec), place = decisionsPlace(spec, spec.blocks[idx]);
    if (!n || place === "top") return null;
    // how many blocks come before it on the page: an end box follows every content block
    var pos = place === "end" ? spec.blocks.filter(function (x) { return isObj(x) && x.type !== "decisions" && x.type !== "sources"; }).length : idx;
    if (pos < 2) return null;
    return { n: n, text: n + (n === 1 ? " decision" : " decisions") + " for you" };
  }

  function header(spec, now) {
    var variant = headerVariant(spec), fr = freshness(spec, now), pr = isPrint(), meta0 = isObj(spec._meta) ? spec._meta : {};
    var root = doc.documentElement, branded = !!(root && root.hasAttribute && (root.hasAttribute("data-light") || root.hasAttribute("data-dark")));
    var tag = h("header", variant === "standard" ? "page-head" : "head-" + variant), hd = tag; // hd: where the parts go
    var stale = null;
    if (fr.stale && !pr) {
      stale = h("div", "stale", fr.stale);
      stale.setAttribute("role", "status");
    }
    var hasLabel = typeof spec.label === "string" && spec.label !== "", hasStatus = isObj(spec.status) && typeof spec.status.text === "string" && spec.status.text !== "";
    var ask = !pr && !branded ? askChip(spec) : null;
    var nDec = hasStatus || ask ? 0 : openDecisions(spec), stat = hasStatus ? spec.status : nDec ? { text: nDec + (nDec === 1 ? " decision needed" : " decisions needed"), tone: "warn" } : null;
    hasStatus = !!stat;
    function chipEl() {
      var chip = h("span", "status " + (BADGE_TONES.indexOf(stat.tone) >= 0 ? stat.tone : "neutral"));
      chip.append(h("span", "dot"), doc.createTextNode(stat.text));
      return chip;
    }
    function askEl() {
      var a = h("a", "askchip", ask.text + " ");
      a.href = "#decisions";
      var ar = h("span", "", "↓");
      ar.setAttribute("aria-hidden", "true");
      a.append(ar);
      return a;
    }
    // date, author, "for <to>", scope, the age, the comparison: the facts line every variant but the memo shows
    function metaParts(metaEl, skip) {
      var parts = [];
      function sep() { if (parts.length) metaEl.append(doc.createTextNode(" · ")); parts.push(1); }
      if (spec.date && skip.indexOf("date") < 0) { sep(); when(metaEl, spec.date, true); }
      if (spec.author && skip.indexOf("author") < 0) { sep(); metaEl.append(doc.createTextNode(spec.author)); }
      if (spec.to && skip.indexOf("to") < 0) { sep(); metaEl.append(doc.createTextNode("for " + spec.to)); }
      if (spec.scope && skip.indexOf("scope") < 0) { sep(); metaEl.append(doc.createTextNode(spec.scope)); }
      if (fr.age && !pr && skip.indexOf("age") < 0) metaEl.append(h("span", "age", (parts.length ? " · " : "") + fr.age)); // the separator is inside so hiding the age hides it too
      if (isObj(meta0.compare) && typeof meta0.compare.date === "string" && skip.indexOf("compare") < 0) {
        sep(); metaEl.append(doc.createTextNode("compared with "));
        when(metaEl, meta0.compare.date, false);
      }
      return parts.length > 0 || (fr.age && !pr && skip.indexOf("age") < 0);
    }
    function revLine() {
      if (typeof meta0.rev !== "number" || !(meta0.rev >= 2 || meta0.note)) return null;
      var rv = h("p", "rev"), rn = h("span", "rev-n", "Rev " + meta0.rev);
      rv.append(rn);
      if (typeof meta0.published === "string") { rv.append(doc.createTextNode(" · ")); when(rv, meta0.published, false); }
      if (meta0.note) rv.append(doc.createTextNode(" · “" + meta0.note + "”"));
      return rv;
    }
    function prepared() { return spec.client ? h("p", "prepared", "Prepared for " + spec.client) : null; }
    function add(parent, el) { if (el) parent.append(el); }
    var title = spec.title;
    if (variant === "standard") {
      if (hasLabel || hasStatus || ask) {
        var eb = h("div", "eyebrow");
        if (hasLabel) eb.append(h("span", "label", spec.label));
        if (hasStatus) eb.append(chipEl());
        if (ask) eb.append(askEl());
        hd.append(eb);
      }
      hd.append(h("h1", "", title));
      if (spec.summary) hd.append(h("p", "lede", spec.summary));
      add(hd, prepared());
      var pm = h("p", "meta");
      if (metaParts(pm, [])) hd.append(pm);
      add(hd, revLine());
    } else if (variant === "compact") {
      // the label leads the title unless the title already says it
      if (hasLabel && title.toLowerCase().indexOf(spec.label.toLowerCase()) < 0) title = spec.label + ": " + title;
      hd.append(h("h1", "", title));
      if (hasStatus) hd.append(chipEl());
      var cm = h("span", "meta");
      if (metaParts(cm, [])) hd.append(cm);
      if (spec.summary) hd.append(h("p", "lede", spec.summary));
      add(hd, prepared());
      if (ask) hd.append(askEl());
      add(hd, revLine());
    } else if (variant === "masthead") {
      if (hasLabel) hd.append(h("div", "kicker", spec.label));
      hd.append(h("h1", "", title));
      if (spec.summary) hd.append(h("p", "lede", spec.summary));
      add(hd, prepared());
      var by = h("p", "byline"), bits = 0;
      if (hasStatus) { by.append(chipEl()); bits++; }
      var facts = h("span", "byline-facts");
      if (metaParts(facts, ["scope", "compare"])) { by.append(facts); bits++; }
      if (bits) hd.append(by);
      var by2 = h("p", "byline"), sc = h("span", "byline-facts"), by2n = 0;
      if (spec.scope) { sc.append(doc.createTextNode(spec.scope)); by2.append(sc); by2n++; }
      var cmp = h("span", "byline-facts");
      if (isObj(meta0.compare) && typeof meta0.compare.date === "string") {
        cmp.append(doc.createTextNode((spec.scope ? " · " : "") + "compared with "));
        when(cmp, meta0.compare.date, false);
        by2.append(cmp); by2n++;
      }
      if (by2n) hd.append(by2);
      add(hd, revLine());
      if (ask) hd.append(askEl());
    } else if (variant === "band") {
      var inner = h("div", "inner");
      if (hasLabel || hasStatus || ask) {
        var be = h("div", "eyebrow");
        if (hasLabel) be.append(h("span", "label", spec.label));
        if (hasStatus) be.append(chipEl());
        if (ask) be.append(askEl());
        inner.append(be);
      }
      inner.append(h("h1", "", title));
      if (spec.summary) inner.append(h("p", "lede", spec.summary));
      add(inner, prepared());
      var bm = h("p", "meta");
      if (metaParts(bm, [])) inner.append(bm);
      add(inner, revLine());
      hd.append(inner);
    } else { // memo
      hd.append(h("div", "memo-word", hasLabel ? spec.label : "Memo"));
      var dl = h("dl");
      function row(k, fill, cls) {
        var dt = h("dt", cls || "", k), dd = h("dd", cls || "");
        fill(dd);
        dl.append(dt, dd);
      }
      if (spec.to) row("To", function (dd) { dd.append(doc.createTextNode(spec.to)); });
      if (spec.author) row("From", function (dd) { dd.append(doc.createTextNode(spec.author)); });
      if (spec.date) row("Date", function (dd) {
        when(dd, spec.date, true);
        if (fr.age && !pr) dd.append(h("span", "age", " · " + fr.age));
      });
      if (spec.scope) row("Scope", function (dd) { dd.append(doc.createTextNode(spec.scope)); });
      row("Re", function (dd) { dd.append(h("h1", "", title)); }, "re");
      hd.append(dl);
      if (hasStatus || ask) {
        var act = h("div", "memo-flags");
        if (hasStatus) act.append(chipEl());
        if (ask) act.append(askEl());
        hd.append(act);
      }
      if (spec.summary) hd.append(h("p", "lede", spec.summary));
      add(hd, prepared());
      if (isObj(meta0.compare) && typeof meta0.compare.date === "string") {
        var cp = h("p", "meta", "compared with ");
        when(cp, meta0.compare.date, false);
        hd.append(cp);
      }
      add(hd, revLine());
    }
    if (stale && variant !== "band") tag.prepend(stale); // the banner sits above every variant; a band is outside main, so render puts its banner in main
    return { el: tag, stale: stale, band: variant === "band" };
  }

  // A collapsed block: the title becomes the summary line of a details element. It is closed on screen and
  // open when printing (render time with ?print=1, and beforeprint) so a PDF shows everything.
  function collapse(el, title) {
    var head = el.querySelector(":scope > h2, :scope > h3");
    var cnt = head && head.querySelector(".count");
    if (head) head.remove();
    var d = h("details", "block collapsible");
    d.open = isPrint();
    var sm = h("summary", "", title);
    if (cnt) sm.append(doc.createTextNode(" "), cnt);
    d.append(sm, el);
    d.addEventListener("toggle", function () { state.resizers.forEach(function (f) { f(); }); });
    return d;
  }
  // One tab strip for a run of tabbed blocks: a tablist and one panel per distinct label (blocks sharing a
  // label share a panel, in spec order). The first tab is active. Panels are hidden with the hidden attribute
  // on screen; print CSS shows them all, each under its label as a heading.
  function tabStrip(labels, items) {
    var box = h("div", "tabs-block"), list = h("div", "tablist"), tabs = [], panels = [];
    list.setAttribute("role", "tablist");
    function select(n, focus) {
      tabs.forEach(function (t, j) {
        t.setAttribute("aria-selected", j === n ? "true" : "false");
        t.tabIndex = j === n ? 0 : -1;
        // a printed page shows every panel, and a chart built in a hidden panel would be 0x0: with ?print=1 none is hidden
        panels[j].hidden = j !== n && !isPrint();
      });
      if (focus && tabs[n].focus) tabs[n].focus();
      state.resizers.forEach(function (f) { f(); });
    }
    labels.forEach(function (label, n) {
      var t = h("button", "tab", label), p = h("div", "tabpanel");
      t.type = "button";
      t.setAttribute("role", "tab");
      p.setAttribute("role", "tabpanel");
      p.append(h(state.inSec ? "h3" : "h2", "tab-label", label));
      var mine = items.filter(function (it) { return it.label === label; });
      // a lone block titled like its tab: the tab says it, so the h2 goes and its "(N)" moves onto the tab button
      // (the table keeps updating the moved span); print still shows the .tab-label heading
      var only = mine.length === 1 ? mine[0] : null, head = only && only.el.children ? only.el.children[0] : null;
      if (head && only.title.trim() !== "" && only.title.trim().toLowerCase() === label.trim().toLowerCase() && head.className === "" && /^h[23]$/.test(String(head.tagName || head.tag).toLowerCase())) {
        for (var c = 0; c < head.children.length; c++) {
          if (head.children[c].className === "count") { t.append(doc.createTextNode(" "), head.children[c]); break; }
        }
        only.el.removeChild(head);
      }
      mine.forEach(function (it) { p.append(it.el); });
      t.addEventListener("click", function () { select(n, false); });
      t.addEventListener("keydown", function (e) {
        var to = e.key === "ArrowRight" ? (n + 1) % labels.length : e.key === "ArrowLeft" ? (n + labels.length - 1) % labels.length
          : e.key === "Home" ? 0 : e.key === "End" ? labels.length - 1 : -1;
        if (to < 0) return;
        if (e.preventDefault) e.preventDefault();
        select(to, true);
      });
      tabs.push(t); panels.push(p); list.append(t);
    });
    box.append(list);
    panels.forEach(function (p) { box.append(p); });
    select(0, false);
    return box;
  }
  function setDetails(open) {
    var all = doc.querySelectorAll("details.collapsible");
    for (var i = 0; i < all.length; i++) {
      if (open) { all[i].setAttribute("data-was", all[i].open ? "1" : "0"); all[i].open = true; }
      else if (all[i].getAttribute("data-was") !== null) { all[i].open = all[i].getAttribute("data-was") === "1"; all[i].removeAttribute("data-was"); }
    }
  }

  // ---- sections and the contents list ----
  // A section is a heading that groups the blocks after it, up to the next section. Slugs are lowercase
  // alphanumerics joined by "-", 40 characters at most ("section" when nothing is left); a repeat gets -2, -3.
  // Numbers count the numbered sections only, from 1.
  var SLUG_MAX = 40;
  function slugify(t) {
    var s = String(t).toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "");
    if (s.length > SLUG_MAX) s = s.slice(0, SLUG_MAX).replace(/-+$/, "");
    return s || "section";
  }
  // [{index, title, slug, num}] for every valid section block, in order; num is null when not numbered.
  // A page with a sources block keeps the slug "sources" for it.
  function outline(blocks, hasSources, numberedByDefault) {
    var used = {}, n = 0, out = [];
    if (hasSources) used.sources = 1;
    if ((Array.isArray(blocks) ? blocks : []).some(function (b) { return isObj(b) && b.type === "decisions"; })) used.decisions = 1;
    (Array.isArray(blocks) ? blocks : []).forEach(function (b, i) {
      if (!isObj(b) || b.type !== "section" || validateBlock(b).length) return;
      var base = slugify(b.title), slug = base, k = 1;
      while (used[slug]) { k++; slug = base + "-" + k; }
      used[slug] = 1;
      out.push({ index: i, title: b.title, slug: slug, num: (b.numbered === undefined ? numberedByDefault !== false : b.numbered) ? ++n : null });
    });
    return out;
  }
  // The contents list shows with toc: on, or auto when there are 4 or more sections on a page whose shape allows it (not a board, story, scorecard, comparison, timeline or gallery).
  function showToc(spec, count) {
    if (!count || spec.toc === "off") return false;
    return spec.toc === "on" || (count >= 4 && shapeDefaults(spec).toc); // auto skips a board: its panels are the navigation
  }
  function revealTarget(t, main) {
    for (var n = t; n && n !== main; n = n.parentNode) if (String(n.tagName || "").toLowerCase() === "details") n.open = true;
  }
  function goTo(id, main) {
    var t = doc.getElementById(id);
    if (!t) return false;
    revealTarget(t, main);
    if (t.scrollIntoView) t.scrollIntoView({ block: "start" });
    // keyboard users land on the target: a section is not focusable by itself
    if (t.focus) { if (t.tabIndex === undefined || t.tabIndex < 0) t.tabIndex = -1; t.focus({ preventScroll: true }); }
    return true;
  }
  // entries: [{id, num, title}]. Returns the two lists: details.toc-m (under the header, below 1200px) and
  // nav.toc-rail (a sticky rail from 1200px; a plain list in print). kit.css shows one of them.
  function buildToc(entries, main, nSecs) {
    var m = h("details", "toc toc-m"), sm = h("summary", ""), nav = h("nav", "toc toc-rail"), res;
    var count = nSecs + " section" + (nSecs === 1 ? "" : "s");
    sm.append(h("span", "", "Contents"), h("span", "toc-count", count));
    m.append(sm);
    nav.setAttribute("aria-label", "Contents");
    nav.append(h("p", "toc-h", "Contents"));
    var links = [];
    [m, nav].forEach(function (box) {
      var ol = h("ol", "");
      entries.forEach(function (en) {
        var li = h("li", ""), a = h("a", "", "");
        a.href = "#" + en.id;
        if (en.num !== null && en.num !== undefined) a.append(h("span", "toc-n", String(en.num)));
        a.append(doc.createTextNode(en.title));
        if (en.count) a.append(h("span", "toc-c", String(en.count)));
        a.addEventListener("click", function (e) {
          if (e && e.preventDefault) e.preventDefault();
          if (box === m) m.open = false;
          if (res.onPick) res.onPick(en.id);
          if (goTo(en.id, main)) { try { global.location.hash = en.id; } catch (x) { /* a sandboxed frame may refuse */ } }
        });
        li.append(a);
        ol.append(li);
        links.push({ id: en.id, a: a });
      });
      box.append(ol);
    });
    res = { details: m, rail: nav, links: links, onPick: null };
    return res;
  }
  // Marks the current entry: the last section whose top has passed 25% of the viewport height, tracked by an
  // IntersectionObserver on each section. Two cases the 25% rule misses: at the very bottom of the page the
  // last short sections never reach the line, so the last one showing is current; and a clicked entry stays
  // current until the next scroll that moves more than 50px.
  function trackToc(toc, secs) {
    if (!global.IntersectionObserver || isPrint()) return;
    var passed = [], pinned = null, pinY = null;
    function y() { return global.scrollY || global.pageYOffset || 0; }
    function mark() {
      var cur = -1, i;
      var de = doc.documentElement;
      if (pinned !== null) {
        for (i = 0; i < secs.length; i++) if (secs[i].id === pinned) cur = i;
      } else if (de && de.scrollHeight && global.innerHeight + y() >= de.scrollHeight - 2) {
        for (i = 0; i < secs.length; i++) if (secs[i].el.getBoundingClientRect().top < global.innerHeight) cur = i;
      } else {
        passed.forEach(function (p, k) { if (p) cur = k; });
        // nothing has passed the 25% line yet (page top): the first tracked block in view is current, so a
        // decisions box that opens the page is highlighted while it is on screen
        if (cur < 0) for (i = 0; i < secs.length; i++) {
          var el = secs[i].el, r = el && typeof el.getBoundingClientRect === "function" ? el.getBoundingClientRect() : null;
          if (r && r.bottom > 0 && r.top < global.innerHeight) { cur = i; break; }
        }
      }
      toc.links.forEach(function (l) {
        var on = cur >= 0 && l.id === secs[cur].id;
        l.a.className = on ? "cur" : "";
        if (on) l.a.setAttribute("aria-current", "location"); else l.a.removeAttribute("aria-current");
      });
    }
    toc.onPick = function (id) { pinned = id; pinY = null; mark(); };
    var io = new global.IntersectionObserver(function (es) {
      es.forEach(function (e) {
        for (var i = 0; i < secs.length; i++) if (secs[i].el === e.target) passed[i] = e.boundingClientRect.top <= global.innerHeight * 0.25;
      });
      mark();
    }, { rootMargin: "0px 0px -75% 0px", threshold: [0, 1] });
    secs.forEach(function (x, i) { passed[i] = false; io.observe(x.el); });
    if (global.addEventListener) global.addEventListener("scroll", function () {
      if (pinned !== null) {
        if (pinY === null) pinY = y(); // the jump itself
        else if (Math.abs(y() - pinY) > 50) pinned = null;
      }
      mark();
    }, { passive: true });
  }
  // A hash on load (or a hash change) scrolls to its target and opens a collapsed block that holds it.
  // A hash that matches nothing is ignored.
  function followHash(main) {
    var raw = global.location && global.location.hash ? String(global.location.hash).slice(1) : "";
    if (!raw) return;
    var id = raw;
    try { id = decodeURIComponent(raw); } catch (e) { /* use it as written */ }
    goTo(id, main);
  }

  // theme: CSS hooks only. data-style, data-accent and data-width go on the html element (kit.css maps them to the active
  // scheme's palette, and ignores accent on a branded page); a compact page gets a class on main. Width does not
  // apply to a dashboard, which has its own.
  function applyTheme(spec, main) {
    var root = doc.documentElement, t = isObj(spec.theme) ? spec.theme : {};
    // a technical page is compact unless the author asks for comfortable
    if (t.density === "compact" || (t.style === "technical" && t.density !== "comfortable")) main.className = (main.className ? main.className + " " : "") + "compact";
    if (!root || !root.setAttribute) return;
    root.removeAttribute("data-accent"); root.removeAttribute("data-width"); root.removeAttribute("data-style");
    if (STYLES.indexOf(t.style) > 0) root.setAttribute("data-style", t.style); // quiet is the kit with no attribute
    if (ACCENTS.indexOf(t.accent) >= 0) root.setAttribute("data-accent", t.accent);
    var board = resolveShape(spec) === "board";
    var width = t.width || (STYLES.indexOf(t.style) > 0 ? "" : shapeDefaults(spec).width); // an explicit width beats a style, which beats the shape
    if ((width === "prose" || width === "wide") && !board) root.setAttribute("data-width", width); // a board keeps its own width
  }

  function render() {
    var main = doc.getElementById("kit-main") || doc.querySelector("main");
    if (!main) { main = doc.createElement("main"); doc.body.prepend(main); }
    main.replaceChildren();
    main.className = ""; // set below: "dashboard" for shape: board; has-sections and has-toc when there are sections
    state = { redraws: [], resizers: [], work: [], inSec: false, meta: null, blocks: null, at: -1 };
    var el = doc.getElementById("spec"), spec;
    if (!el) { main.append(errorCard("Spec missing", [["#spec", 'no <script type="application/json" id="spec"> element'] ])); return Promise.resolve(); }
    try { spec = JSON.parse(el.textContent); }
    catch (e) { main.append(errorCard("Spec is not valid JSON", [["#spec", e.message]])); return Promise.resolve(); }

    var topErrs = validateSpec(spec);
    // the blocks array is checked per block below; only report top-level problems here
    if (topErrs.length) main.append(errorCard("Spec problem", topErrs.map(function (e) { return [e[0], e[1]]; })));
    if (!isObj(spec) || typeof spec.title !== "string") return Promise.resolve();
    doc.title = spec.title;
    if (resolveShape(spec) === "board") main.className = "dashboard"; // CSS only: denser cards; no schema or structure change
    applyTheme(spec, main);
    // relative columns measure from the spec's own date, never the viewer's clock
    if (typeof spec.date === "string" && !isNaN(Date.parse(spec.date))) { state.now = Date.parse(spec.date); state.nowDay = Date.parse(spec.date.slice(0, 10)); }
    var hdr = header(spec, Date.now()), head = hdr.el;
    ["header.head-band", "div.head-stale"].forEach(function (sel) { // a re-render drops the last band and its banner
      var old = doc.querySelector ? doc.querySelector(sel) : null;
      if (old && old.parentNode && old !== main) old.parentNode.removeChild(old);
    });
    if (hdr.band) {
      // a band is full width, so it sits before main; the stale banner stays in main's width, above the page
      main.parentNode.insertBefore(head, main);
      if (hdr.stale) { // the stale banner sits above the band, in the page column's width
        var sw = h("div", "head-stale");
        sw.append(hdr.stale);
        main.parentNode.insertBefore(sw, head);
      }
    } else main.append(head);
    var headEnd = main.children.length; // what is in main before the first block
    var topNode = hdr.band ? null : head; // the toc and a top decisions box follow it
    function afterTop() { return topNode ? topNode.nextSibling : main.firstChild; }
    state.specDay = typeof spec.date === "string" && isDateOnly(spec.date.slice(0, 10)) ? spec.date.slice(0, 10) : "";
    var hoisted = null, decPlace = "top", decAt = -1, endDec = null; // the decisions box: top (under the header), inline or end

    var blocks = Array.isArray(spec.blocks) ? spec.blocks : [];
    // _meta.tables is keyed by the block's index in the spec (not its place in the page), so blocks render with
    // their spec index in state.at
    state.meta = isObj(spec._meta) ? spec._meta : null; state.blocks = blocks;
    var hasSources = false;
    var outl = outline(blocks, blocks.some(function (b) { return isObj(b) && b.type === "sources"; }), shapeDefaults(spec).num);
    var secAt = {};
    outl.forEach(function (o) { secAt[o.index] = o; });
    var box = main, secs = [], tocWanted = showToc(spec, outl.length);
    if (outl.length) main.className = (main.className ? main.className + " " : "") + "has-sections" + (tocWanted ? " has-toc" : "");
    var toc = null, srcOk = blocks.some(function (b) { return isObj(b) && b.type === "sources" && !validateBlock(b).length; });
    // Consecutive spanned blocks share a row (kit.css stacks them on narrow screens and in print). A row is
    // half half, third third third, two_thirds third or third two_thirds; blocks are grouped greedily. A lone
    // half block, or one whose neighbour is a full block or an error card, takes the full width; a run of
    // thirds that does not fill a row keeps its grid with the remaining column empty.
    var pending = [];
    function flushPending() {
      var sp = pending.map(function (x) { return x.span; }).join(" "), els = pending.map(function (x) { return x.el; });
      pending = [];
      if (!els.length) return;
      if (sp === "half") { box.append(els[0]); return; }
      var row = h("div", sp.indexOf("half") >= 0 ? "pair" : sp.indexOf("two_thirds") < 0 ? "cols3" : sp === "third two_thirds" ? "cols12" : "cols21");
      row.append.apply(row, els);
      box.append(row);
    }
    // break_before on the very first thing after the header (or on the first block under a section heading) would
    // only leave a page holding a heading: it is dropped. A hoisted decisions box counts as something before it.
    var hasDec = blocks.some(function (x) { return isObj(x) && x.type === "decisions" && decisionsPlace(spec, x) === "top"; });
    function firstOnPage() {
      if (pending.length || run) return false;
      if (box === main) return main.children.length <= headEnd && !hasDec;
      return box.children.length <= (box.querySelector(":scope > .sec-intro") ? 2 : 1);
    }
    var ROWS = ["half half", "third third third", "two_thirds third", "third two_thirds"];
    function place(el, span) {
      if (ROWSPAN.indexOf(span) < 0) { flushPending(); box.append(el); return; }
      var cur = pending.map(function (x) { return x.span; });
      var next = cur.concat([span]).join(" ");
      if (!ROWS.some(function (r) { return r.indexOf(next) === 0; })) { flushPending(); next = span; }
      pending.push({ el: el, span: span });
      if (ROWS.indexOf(next) >= 0) flushPending();
    }
    // a run of tabbed blocks with 2+ distinct labels becomes one tab strip; fewer is a spec problem (reported
    // above) and the blocks render untabbed
    var run = null, runs = tabRuns(blocks).filter(function (r) { return r.labels.length >= 2; });
    function flushRun() {
      if (!run) return;
      place(tabStrip(run.labels, run.items), "");
      run = null;
    }
    blocks.forEach(function (b, i) {
      var r = runs.filter(function (x) { return i >= x.start && i <= x.end; })[0];
      var el, span = "", errs = validateBlock(b);
      var sec = secAt[i];
      if (sec) {
        // a section closes whatever is open, then starts a wrapper that takes the blocks that follow
        flushRun();
        flushPending();
        var w = h("section", "sec");
        if (b.break_before === true && !firstOnPage()) w.className += " brk";
        w.id = "s-" + sec.slug;
        var hd = h("h2", "sec-title");
        if (sec.num !== null) hd.append(h("span", "sec-n", String(sec.num)));
        hd.append(doc.createTextNode(sec.title));
        w.append(hd);
        if (b.text) w.append(inl(h("p", "sec-intro"), b.text));
        main.append(w);
        box = w;
        state.inSec = true;
        secs.push({ id: w.id, el: w, num: sec.num, title: sec.title });
        return;
      }
      if (b.type === "sources" && !errs.length) {
        // sources is never numbered and sits outside the last section
        flushRun();
        flushPending();
        box = main;
        state.inSec = false;
        if (endDec) { main.append(endDec); endDec = null; } // an end box comes before the sources
      }
      if (errs.length) {
        el = errorCard("Block " + i + (isObj(b) && typeof b.type === "string" ? " (" + b.type + ")" : ""),
          errs.map(function (e) { return ["blocks[" + i + "]." + e[0], e[1]]; }));
      } else {
        if (b.type === "sources") hasSources = true;
        state.at = i;
        try { el = b.collapsed ? collapse(R[b.type](b), b.title) : R[b.type](b); span = b.span; if (b.type === "sources") el.id = "sources"; }
        catch (e) { el = errorCard("Block " + i + " (" + b.type + ") failed to render", [["blocks[" + i + "]", String(e && e.message || e)]]); }
      }
      // break_before starts a new page in print; the first block on the page has nothing to break from
      if (!errs.length && (b.emphasis === "strong" || b.emphasis === "quiet")) el.classList.add("em-" + b.emphasis);
      if (!errs.length && b.break_before === true && b.type !== "decisions" && !firstOnPage()) el.classList.add("brk");
      // under a masthead header, a hero straight after it is centred like the header
      if (!errs.length && b.type === "hero" && headerVariant(spec) === "masthead" && firstOnPage()) el.classList.add("center");
      if (!errs.length && b.type === "quote" && b.size === "pull" && headerVariant(spec) === "masthead") { var pq = el.querySelector && el.querySelector("blockquote.pull"); if (pq) pq.classList.add("center"); }
      if (isObj(b) && b.type === "decisions") {
        if (hoisted) el = errorCard("Block " + i + " (decisions)", [["blocks[" + i + "].type", "only one decisions block per spec"]]);
        else if (!errs.length) {
          hoisted = el; hoisted.id = "decisions"; decPlace = decisionsPlace(spec, b); decAt = i;
          if (decPlace === "top") return;
          if (decPlace === "end") { endDec = el; return; }
          // inline: placed where it sits, below
        }
      }
      if (!r) { flushRun(); place(el, span); return; }
      if (!run || run.r !== r) { flushRun(); run = { r: r, labels: r.labels, items: [] }; }
      run.items.push({ label: b.tab, el: el, title: isObj(b) && typeof b.title === "string" ? b.title : "" });
    });
    flushRun();
    flushPending();
    box = main;
    if (endDec) main.append(endDec);
    if (hoisted && decPlace === "top") main.insertBefore(hoisted, afterTop());
    // The contents list goes right after the header, after the decisions box when there is one (after the cover
    // on a branded page, which is a separate page before main). "Decisions needed" with its open count leads the
    // entries; it is built after the blocks because the decisions block reports its count while it renders.
    if (tocWanted) {
      var ents = [];
      var decEnt = hoisted && state.decisions ? { id: "decisions", num: null, title: state.decisions.title, count: state.decisions.open } : null;
      if (decEnt && decPlace === "top") { ents.push(decEnt); decEnt = null; }
      outl.forEach(function (o) {
        if (decEnt && decPlace === "inline" && decAt < o.index) { ents.push(decEnt); decEnt = null; }
        ents.push({ id: "s-" + o.slug, num: o.num, title: o.title });
      });
      if (decEnt) ents.push(decEnt); // an end box, or an inline one after the last section
      if (srcOk) ents.push({ id: "sources", num: null, title: "Sources" });
      toc = buildToc(ents, main, outl.length);
      var after = hoisted && decPlace === "top" ? hoisted.nextSibling : afterTop();
      main.insertBefore(toc.details, after);
      main.insertBefore(toc.rail, after);
    }
    if (toc) {
      var tracked = secs.slice(), srcEl = srcOk ? doc.getElementById("sources") : null;
      if (hoisted && state.decisions) {
        var dAt = decPlace === "top" ? 0 : decPlace === "end" ? tracked.length : tracked.filter(function (t) { return outl.some(function (o) { return "s-" + o.slug === t.id && o.index < decAt; }); }).length;
        tracked.splice(dAt, 0, { id: "decisions", el: hoisted });
      }
      if (srcEl) tracked.push({ id: "sources", el: srcEl });
      trackToc(toc, tracked);
    }
    var srcRule = shapeDefaults(spec).src;
    if (srcRule === "stat") srcRule = blocks.some(function (b) { return isObj(b) && STAT_BLOCKS.indexOf(b.type) >= 0; }) ? "yes" : "no";
    if (!hasSources && srcRule === "yes") {
      var w = h("div", "card notice");
      w.append(h("b", "", "No sources"), doc.createTextNode("This " + (SHAPES.indexOf(spec.shape) >= 0 ? spec.shape : spec.kind) + " has no sources block, so its numbers cannot be traced. Add one."));
      main.append(w);
    }
    followHash(main);
    return Promise.all(state.work).then(function () {
      // charts and diagrams settle after the first paint and can move the target: look again
      if (global.location && global.location.hash) followHash(main);
    });
  }

  var Kit = { version: 1, render: render, calloutLayout: calloutLayout, validate: validateSpec, validateBlock: validateBlock, fmt: fmt, visibleRows: visibleRows, rowKey: rowKey, compareMarks: compareMarks, compareNote: compareNote, tableCards: tableCards, primaryColumn: primaryColumn, rowCap: ROW_CAP, cardCap: CARD_CAP, relativeText: relativeText, sortRows: sortRows, isDark: isDark, decisionMessage: decisionMessage, appLink: appLink, openDecisions: openDecisions, freshness: freshness, inline: inl, inlineTokens: inlineTokens, inlineProblem: inlineProblem, outline: outline, slugify: slugify, showToc: showToc, resolveShape: resolveShape, headerVariant: headerVariant, decisionsPlace: decisionsPlace, askChip: askChip, blockTypes: Object.keys(SCHEMA) };
  global.Kit = Kit;

  if (global.matchMedia) {
    var mq = global.matchMedia("(prefers-color-scheme: dark)");
    var onScheme = function () { state.redraws.forEach(function (f) { f(); }); };
    if (mq.addEventListener) mq.addEventListener("change", onScheme); else if (mq.addListener) mq.addListener(onScheme);
  }
  // Charts are canvases sized for the screen layout: fit them to the page
  // box before printing and back afterwards.
  var onPrintLayout = function () { state.resizers.forEach(function (f) { f(); }); };
  // redraw on the phone breakpoint; print repaints in light colours, without animation
  if (global.matchMedia) {
    var nmq = global.matchMedia(NARROW_MQ), onNarrow = function () { state.redraws.forEach(function (f) { f(); }); };
    if (nmq.addEventListener) nmq.addEventListener("change", onNarrow); else if (nmq.addListener) nmq.addListener(onNarrow);
  }
  // halves share a row from 900px up: charts inside them must resize when the row appears or goes
  if (global.matchMedia) {
    var wmq = global.matchMedia("(min-width: 900px)");
    if (wmq.addEventListener) wmq.addEventListener("change", onPrintLayout); else if (wmq.addListener) wmq.addListener(onPrintLayout);
  }
  // Chrome's print-to-PDF applies the print media type without firing beforeprint: size the charts then too
  if (global.matchMedia) {
    var pmq = global.matchMedia("print");
    if (pmq.addEventListener) pmq.addEventListener("change", onPrintLayout); else if (pmq.addListener) pmq.addListener(onPrintLayout);
  }
  if (global.addEventListener) {
    global.addEventListener("beforeprint", function () {
      printing = true;
      setDetails(true);
      doc.documentElement.setAttribute("data-print", "");
      state.redraws.forEach(function (f) { f(); });
      onPrintLayout();
    });
    global.addEventListener("afterprint", function () {
      printing = false;
      setDetails(false);
      doc.documentElement.removeAttribute("data-print");
      state.redraws.forEach(function (f) { f(); });
      onPrintLayout();
    });
  }
  if (global.addEventListener) global.addEventListener("hashchange", function () { var m = doc.getElementById("kit-main") || doc.querySelector("main"); if (m) followHash(m); });
  if (doc.getElementById("spec")) render();
})(typeof window !== "undefined" ? window : this);
