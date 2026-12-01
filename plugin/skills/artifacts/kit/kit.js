/* agentctl artifact kit: renders <script type="application/json" id="spec"> into <main>. No dependencies, ES2020. Contract: kit/SPEC.md. */
(function (global) {
  "use strict";

  var doc = global.document;
  var TONES = ["info", "good", "warn", "bad"];
  var TYPES = ["number", "percent", "currency", "duration", "date", "datetime", "text", "status"];
  var UNKNOWN = "unknown";
  var CHECK_STATUSES = ["done", "todo", "blocked", "skipped"];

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
    currency: function (v, code) {
      if (isNil(v)) return UNKNOWN;
      if (!isNum(v)) return String(v);
      var d = Math.abs(v) >= 1000 ? 0 : 2;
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
    // chart value with its unit: a unit starting with "%" is a percent ("99.8% uptime")
    withUnit: function (v, u) { return pctUnit(u) ? pct(v) + u.slice(1) : NF.format(v) + (u ? " " + u : ""); },
    by: function (type, v, code) {
      var f = fmt[type] || fmt.text;
      return f(v, code);
    },
    signed: function (type, v, code) {
      var out = fmt.by(type, v, code);
      if (!isNum(v) || v <= 0) return out;
      return out.charAt(0) === ">" || out.charAt(0) === "<" ? out.charAt(0) + "+" + out.slice(1) : "+" + out;
    }
  };

  var STATUS_TONES = {
    good: ["ok", "pass", "passed", "passing", "healthy", "good", "done", "success", "succeeded", "green", "up"],
    warn: ["warn", "warning", "degraded", "pending", "slow", "partial", "yellow", "running"],
    bad: ["fail", "failed", "failing", "error", "down", "blocked", "bad", "red", "critical"]
  };
  function statusTone(v) {
    var s = String(v).toLowerCase();
    for (var t in STATUS_TONES) if (STATUS_TONES[t].indexOf(s) >= 0) return t;
    return "";
  }

  // ---- schema: closed set of block types, flat fields ----
  var S = function (o) { return o; };
  var SCHEMA = {
    summary: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: {
        tone: { t: "enum", v: TONES }, title: { t: "str" }, text: { t: "str", req: 1 } } })
    },
    kpis: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: {
        label: { t: "str", req: 1 }, value: { t: "strnum", req: 1, nul: 1 },
        format: { t: "enum", v: ["number", "percent", "currency", "duration", "text"] }, currency: { t: "cur" },
        delta: { t: "strnum" }, trend: { t: "enum", v: ["good", "bad", "neutral"] }, note: { t: "str" },
        breakdown: { t: "arr", of: { label: { t: "str", req: 1 }, value: { t: "strnum", req: 1, nul: 1 } } } } })
    },
    chart: {
      title: S({ t: "str" }),
      chart: S({ t: "enum", req: 1, v: ["line", "bar", "stacked_bar", "doughnut"] }),
      labels: S({ t: "strs", req: 1 }),
      series: S({ t: "arr", req: 1, of: { name: { t: "str", req: 1 }, values: { t: "nums", req: 1 } } }),
      unit: S({ t: "str" }), x_label: S({ t: "str" }), y_label: S({ t: "str" }), note: S({ t: "str" }),
      excluded: S({ t: "strs" }),
      horizontal: S({ t: "bool" }), x_axis: S({ t: "enum", v: ["date"] })
    },
    table: {
      title: S({ t: "str" }),
      columns: S({ t: "arr", req: 1, of: {
        key: { t: "str", req: 1 }, label: { t: "str", req: 1 }, type: { t: "enum", v: TYPES }, currency: { t: "cur" } } }),
      rows: S({ t: "rows", req: 1 }),
      sortable: S({ t: "bool" }), sort_by: S({ t: "str" }), sort_dir: S({ t: "enum", v: ["asc", "desc"] }), note: S({ t: "str" })
    },
    text: { title: S({ t: "str" }), text: S({ t: "str", req: 1 }) },
    mermaid: { title: S({ t: "str" }), source: S({ t: "str", req: 1 }), caption: S({ t: "str" }) },
    comparison: {
      title: S({ t: "str" }),
      options: S({ t: "arr", req: 1, of: {
        name: { t: "str", req: 1 }, description: { t: "str" }, pros: { t: "strs" }, cons: { t: "strs" },
        effort: { t: "str" }, recommended: { t: "bool" } } }),
      recommendation: S({ t: "str" })
    },
    timeline: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: {
        date: { t: "str", req: 1 }, title: { t: "str", req: 1 }, text: { t: "str" }, tone: { t: "enum", v: TONES } } })
    },
    image: {
      title: S({ t: "str" }),
      src: S({ t: "imgsrc" }), alt: S({ t: "str" }),
      images: S({ t: "arr", of: { src: { t: "imgsrc", req: 1 }, alt: { t: "str", req: 1 }, caption: { t: "str" } } }),
      caption: S({ t: "str" }), width: S({ t: "enum", v: ["full", "wide", "narrow"] })
    },
    code: {
      title: S({ t: "str" }),
      code: S({ t: "str", req: 1 }), language: S({ t: "str" }), caption: S({ t: "str" }), line_numbers: S({ t: "bool" })
    },
    steps: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: { title: { t: "str", req: 1 }, text: { t: "str" }, code: { t: "str" }, language: { t: "str" } } })
    },
    checklist: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: {
        text: { t: "str", req: 1 }, status: { t: "enum", v: CHECK_STATUSES }, owner: { t: "str" }, due: { t: "isodate" } } })
    },
    facts: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: { label: { t: "str", req: 1 }, value: { t: "strnum", req: 1, nul: 1 } } })
    },
    quote: { title: S({ t: "str" }), text: S({ t: "str", req: 1 }), attribution: S({ t: "str" }) },
    html: { title: S({ t: "str" }), html: S({ t: "str", req: 1 }) },
    sources: {
      title: S({ t: "str" }),
      items: S({ t: "arr", req: 1, of: { label: { t: "str", req: 1 }, url: { t: "url" }, note: { t: "str" } } })
    }
  };
  var TOP = {
    kind: { t: "enum", req: 1, v: ["report", "dashboard", "comparison", "diagram"] },
    title: { t: "str", req: 1 }, summary: { t: "str" }, date: { t: "isodate" }, author: { t: "str" }, scope: { t: "str" },
    brand: { t: "str" }, client: { t: "str" },
    blocks: { t: "arr", req: 1 }
  };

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
            if (x !== null && typeof x !== "string" && !isNum(x) && typeof x !== "boolean") errs.push([path + "[" + j + "]." + k, "expected a string, number, boolean or null"]);
          });
        });
        break;
      case "arr":
        if (!Array.isArray(val)) { errs.push([path, "expected an array"]); break; }
        if (s.req && val.length === 0) errs.push([path, "must not be empty"]);
        if (s.of) for (i = 0; i < val.length; i++) checkObj(val[i], s.of, path + "[" + i + "]", errs);
        break;
    }
  }
  function checkObj(obj, schema, path, errs) {
    if (!isObj(obj)) { errs.push([path, "expected an object"]); return; }
    Object.keys(obj).forEach(function (k) {
      if (!Object.prototype.hasOwnProperty.call(schema, k)) errs.push([path ? path + "." + k : k, "unknown field"]);
    });
    Object.keys(schema).forEach(function (k) { check(obj[k], schema[k], path ? path + "." + k : k, errs); });
  }

  // cross-field rules that the per-field schema cannot express
  var POST = {
    chart: function (b, errs) {
      if (!Array.isArray(b.labels) || !Array.isArray(b.series)) return;
      b.series.forEach(function (s, i) {
        if (isObj(s) && Array.isArray(s.values) && s.values.length !== b.labels.length)
          errs.push(["series[" + i + "].values", "has " + s.values.length + " values but labels has " + b.labels.length]);
      });
      if (b.chart !== "doughnut" && b.x_axis === "date") {
        b.labels.forEach(function (l, i) {
          if (typeof l !== "string" || !isDateOnly(l)) errs.push(["labels[" + i + "]", "x_axis \"date\" needs ISO dates YYYY-MM-DD (got " + JSON.stringify(l) + ")"]);
        });
      }
      if (b.chart === "doughnut") {
        ["horizontal", "x_axis"].forEach(function (k) {
          if (Object.prototype.hasOwnProperty.call(b, k)) errs.push([k, "a doughnut does not support this field"]);
        });
        if (b.series.length !== 1) errs.push(["series", "a doughnut needs exactly one series"]);
        else if (isObj(b.series[0]) && Array.isArray(b.series[0].values) && b.series[0].values.indexOf(null) >= 0)
          errs.push(["series[0].values", "a doughnut cannot contain null"]);
      }
    },
    table: function (b, errs) {
      if (!Array.isArray(b.columns) || !Array.isArray(b.rows)) return;
      var keys = [];
      b.columns.forEach(function (c, i) {
        if (!isObj(c) || typeof c.key !== "string") return;
        if (keys.indexOf(c.key) >= 0) errs.push(["columns[" + i + "].key", "duplicate column key " + JSON.stringify(c.key)]);
        keys.push(c.key);
      });
      b.rows.forEach(function (r, i) {
        if (isObj(r)) Object.keys(r).forEach(function (k) {
          var ci = keys.indexOf(k);
          if (ci < 0) { errs.push(["rows[" + i + "]." + k, "no column with this key"]); return; }
          var type = b.columns[ci].type, x = r[k];
          if (x === null || (type !== "date" && type !== "datetime")) return;
          if (typeof x !== "string" || !(type === "date" ? isDateOnly(x) || isDateTime(x) : isDateTime(x)))
            errs.push(["rows[" + i + "]." + k, type === "date" ? "expected an ISO date YYYY-MM-DD or an RFC 3339 datetime" : "expected an RFC 3339 datetime such as 2026-11-24T09:30:00Z"]);
        });
      });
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
    comparison: function (b, errs) {
      if (!Array.isArray(b.options)) return;
      if (b.options.length < 2) errs.push(["options", "needs at least 2 options"]);
      var rec = b.options.filter(function (o) { return isObj(o) && o.recommended === true; });
      if (rec.length > 1) errs.push(["options", "at most one option may be recommended"]);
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
      if (k !== "type" && !Object.prototype.hasOwnProperty.call(schema, k)) errs.push([k, "unknown field"]);
    });
    Object.keys(schema).forEach(function (k) { check(b[k], schema[k], k, errs); });
    if (!errs.length && POST[b.type]) POST[b.type](b, errs);
    return errs;
  }
  function validateSpec(spec) {
    var errs = [];
    if (!isObj(spec)) return [["spec", "must be a JSON object"]];
    Object.keys(spec).forEach(function (k) { if (!TOP[k]) errs.push([k, "unknown field"]); });
    Object.keys(TOP).forEach(function (k) { check(spec[k], TOP[k], k, errs); });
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

  function section(b, cls, defaultTitle) {
    var s = h("section", "block block-" + cls);
    var t = b.title || defaultTitle;
    if (t) s.append(h("h2", "", t));
    return s;
  }

  // ---- block renderers ----
  var R = {};

  R.summary = function (b) {
    var s = section(b, "summary"), g = h("div", "callouts");
    b.items.forEach(function (it) {
      var c = h("div", "card callout " + (it.tone || "info"));
      if (it.title) c.append(h("b", "", it.title));
      c.append(doc.createTextNode(it.text));
      g.append(c);
    });
    s.append(g);
    return s;
  };

  // a label with a word too long to fit a phone tile is truncated with an ellipsis instead of broken mid-word
  function longWord(label) {
    return String(label).split(/\s+/).some(function (w) { return w.length > 16; });
  }

  R.kpis = function (b) {
    var s = section(b, "kpis"), g = h("div", "kpis");
    b.items.forEach(function (k) {
      var type = k.format || "number";
      var c = h("div", "card kpi");
      c.append(h("div", "label", k.label));
      var v = h("div", "value", fmt.by(type, k.value, k.currency));
      if (isNil(k.value)) v.classList.add("unknown");
      c.append(v);
      if (!isNil(k.delta)) {
        var d = h("div", "delta " + (k.trend && k.trend !== "neutral" ? k.trend : ""));
        var text = isNum(k.delta) ? fmt.signed(type, k.delta, k.currency) : String(k.delta);
        var first = text.charAt(0);
        var arrow = first === "+" ? "▲ " : first === "-" || first === "−" ? "▼ " : "";
        d.append(doc.createTextNode(arrow + text));
        if (k.trend === "good" || k.trend === "bad") d.append(h("span", "sr", " (" + k.trend + ")"));
        c.append(d);
      }
      if (k.note) c.append(h("div", "note", k.note));
      if (k.breakdown && k.breakdown.length) {
        var ul = h("ul", "breakdown");
        k.breakdown.forEach(function (r) {
          var li = h("li");
          var lab = h("span", longWord(r.label) ? "lab trunc" : "lab", r.label);
          lab.title = String(r.label);
          li.append(lab, h("span", "val", fmt.by(type, r.value, k.currency)));
          ul.append(li);
        });
        c.append(ul);
      }
      g.append(c);
    });
    s.append(g);
    return s;
  };

  function compare(type, a, b) {
    var an = isNil(a), bn = isNil(b);
    if (an || bn) return an === bn ? 0 : an ? 1 : -1; // unknown always last (handled by caller for direction)
    if (type === "date" || type === "datetime") return Date.parse(a) - Date.parse(b) || 0;
    if (isNum(a) && isNum(b)) return a - b;
    return String(a).localeCompare(String(b), "en", { numeric: true });
  }

  function buildTable(columns, rows, opts) {
    opts = opts || {};
    var wrap = h("div", "table-wrap"), table = h("table");
    var thead = h("thead"), hr = h("tr"), tbody = h("tbody");
    var sort = { i: -1, dir: 1 };
    var ths = [];
    function numeric(c) { return c.type === "number" || c.type === "percent" || c.type === "currency" || c.type === "duration"; }
    // the first column is pinned while the table scrolls sideways; a single column has nothing to pin
    function pinned(i) { return i === 0 && columns.length > 1 ? " pin" : ""; }
    function cellClass(c, i) {
      return (numeric(c) ? "num" : c.type === "date" || c.type === "datetime" ? "nowrap" : "") + pinned(i);
    }
    function paint() {
      var order = rows.slice();
      if (sort.i >= 0) {
        var c = columns[sort.i];
        order.sort(function (x, y) {
          var xn = isNil(x[c.key]), yn = isNil(y[c.key]);
          if (xn || yn) return xn === yn ? 0 : xn ? 1 : -1;
          return compare(c.type, x[c.key], y[c.key]) * sort.dir;
        });
      }
      tbody.replaceChildren();
      order.forEach(function (r) {
        var tr = h("tr");
        columns.forEach(function (c, ci) {
          var td = h("td", cellClass(c, ci));
          var v = r[c.key];
          if (isNil(v)) td.append(h("span", "unknown", UNKNOWN));
          else if (c.type === "status") td.append(h("span", "badge " + statusTone(v), String(v)));
          else td.textContent = fmt.by(c.type || "text", v, c.currency);
          tr.append(td);
        });
        tbody.append(tr);
      });
      ths.forEach(function (th, i) {
        if (i === sort.i) th.setAttribute("aria-sort", sort.dir === 1 ? "ascending" : "descending");
        else th.removeAttribute("aria-sort");
      });
    }
    columns.forEach(function (c, i) {
      var th = h("th", (numeric(c) ? "num" : "") + pinned(i));
      th.scope = "col";
      if (opts.sortable === false) th.append(h("span", "", c.label));
      else {
        var btn = h("button", "sort", c.label);
        btn.type = "button";
        btn.addEventListener("click", function () {
          sort = { i: i, dir: sort.i === i ? -sort.dir : 1 };
          paint();
        });
        th.append(btn);
      }
      ths.push(th);
      hr.append(th);
    });
    if (opts.sortBy !== undefined) {
      sort.i = columns.findIndex(function (c) { return c.key === opts.sortBy; });
      if (opts.sortDir === "desc") sort.dir = -1;
    }
    thead.append(hr);
    table.append(thead, tbody);
    wrap.append(table);
    paint();
    return wrap;
  }

  R.table = function (b) {
    var s = section(b, "table");
    s.append(buildTable(b.columns, b.rows, { sortable: b.sortable, sortBy: b.sort_by, sortDir: b.sort_dir }));
    if (b.note) s.append(h("p", "chart-note", b.note));
    return s;
  };

  R.text = function (b) {
    var s = section(b, "text"), box = h("div", "text");
    var list = null, para = null;
    function flush() { list = null; para = null; }
    b.text.split("\n").forEach(function (line) {
      var l = line.trim();
      if (l === "") { flush(); return; }
      if (/^[-*] /.test(l)) {
        para = null;
        if (!list) { list = h("ul"); box.append(list); }
        list.append(h("li", "", l.slice(2).trim()));
      } else {
        list = null;
        if (!para) { para = h("p", "", l); box.append(para); }
        else para.textContent += " " + l;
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
      if (it.text) li.append(h("p", "", it.text));
      if (it.code) li.append(codePre(it.code, { language: it.language }));
      ol.append(li);
    });
    s.append(ol);
    return s;
  };

  var CHECK_GLYPHS = { done: "✓", todo: "○", blocked: "✕", skipped: "–" };
  var CHECK_TONES = { done: "good", todo: "", blocked: "bad", skipped: "muted" };
  R.checklist = function (b) {
    var s = section(b, "checklist"), ul = h("ul", "checklist");
    b.items.forEach(function (it) {
      var st = it.status || "todo";
      var li = h("li", "st-" + st);
      var g = h("span", "glyph " + CHECK_TONES[st], CHECK_GLYPHS[st]);
      g.setAttribute("aria-hidden", "true");
      var body = h("div", "body");
      body.append(h("span", "text", it.text));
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
    var s = section(b, "quote"), bq = h("blockquote", "quote");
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

  R.comparison = function (b) {
    var s = section(b, "comparison"), g = h("div", "options");
    b.options.forEach(function (o) {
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
      r.append(h("b", "", "Recommendation"), h("p", "", b.recommendation));
      s.append(r);
    }
    return s;
  };

  R.timeline = function (b) {
    var s = section(b, "timeline"), ol = h("ol", "timeline");
    b.items.forEach(function (it) {
      var li = h("li", it.tone && it.tone !== "info" ? it.tone : "");
      li.append(h("div", "when", fmt.date(it.date)), h("b", "", it.title));
      if (it.text) li.append(h("div", "", it.text));
      ol.append(li);
    });
    s.append(ol);
    return s;
  };

  R.image = function (b) {
    var s = section(b, "image");
    var list = b.images || [{ src: b.src, alt: b.alt }];
    var wrap = h("div", "images images-" + (b.width || "full") + (list.length > 1 ? " gallery" : ""));
    list.forEach(function (it) {
      var fig = h("figure", "card figure");
      var img = h("img");
      img.src = it.src; img.alt = it.alt; img.loading = "eager";
      fig.append(img);
      if (it.caption) fig.append(h("figcaption", "chart-note", it.caption));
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

  R.mermaid = function (b) {
    var s = section(b, "mermaid"), card = h("div", "card diagram");
    var pre = h("pre", "mermaid", b.source);
    card.append(pre);
    s.append(card);
    if (b.caption) s.append(h("p", "chart-note", b.caption));
    var note = h("p", "chart-note", "Mermaid needs internet access to load; the diagram source is shown instead.");
    note.hidden = true;
    s.append(note);
    var lib = null;
    function paint() {
      pre.textContent = b.source;
      pre.removeAttribute("data-processed");
      lib.initialize({
        startOnLoad: false, securityLevel: "strict", theme: "base",
        themeVariables: {
          darkMode: isDark(), background: cssVar("--bg"), fontFamily: cssVar("--font"),
          primaryColor: cssVar("--card"), primaryTextColor: cssVar("--fg"), primaryBorderColor: cssVar("--muted"),
          secondaryColor: cssVar("--card"), tertiaryColor: cssVar("--bg"),
          lineColor: cssVar("--muted"), textColor: cssVar("--fg"), edgeLabelBackground: cssVar("--bg"), noteBkgColor: cssVar("--card"), noteTextColor: cssVar("--fg"),
          actorBkg: cssVar("--card"), actorBorder: cssVar("--muted"), actorTextColor: cssVar("--fg"), signalColor: cssVar("--muted"), signalTextColor: cssVar("--fg")
        }
      });
      return lib.run({ nodes: [pre] }).catch(function (e) {
        pre.textContent = b.source;
        pre.classList.add("plain");
        note.textContent = "Mermaid could not render this diagram (" + (e && e.message ? e.message : e) + "); the source is shown instead.";
        note.hidden = false;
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
  function isNarrow() { return !isPrint() && !!(global.matchMedia && global.matchMedia(NARROW_MQ).matches); }
  // Bars go horizontal when asked to, or when a phone-width chart has too many categories to label.
  function isHorizontal(b) {
    if (b.chart !== "bar" && b.chart !== "stacked_bar") return false;
    if (typeof b.horizontal === "boolean") return b.horizontal;
    return b.labels.length > MANY_LABELS && isNarrow();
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

  R.chart = function (b) {
    var s = section(b, "chart"), card = h("div", "card");
    var box = h("div", "chart-box"), cv = h("canvas");
    cv.setAttribute("role", "img");
    cv.setAttribute("aria-label", b.title || "Chart");
    box.append(cv);
    card.append(box);
    s.append(card);
    if (b.note) s.append(h("p", "chart-note", b.note));
    (b.excluded || []).forEach(function (t) { s.append(h("p", "chart-note excluded", "Excluded: " + t)); });
    var chart = null;
    function paint(Chart) {
      if (chart) chart.destroy();
      var pal = [1, 2, 3, 4, 5, 6].map(function (i) { return cssVar("--c" + i); });
      var line = cssVar("--line"), muted = cssVar("--muted"), fg = cssVar("--fg"), cardBg = cssVar("--card");
      Chart.defaults.color = muted;
      Chart.defaults.borderColor = line;
      Chart.defaults.font.family = cssVar("--font");
      var unit = b.unit ? " " + b.unit : "";
      var dough = b.chart === "doughnut";
      var type = b.chart === "stacked_bar" ? "bar" : b.chart;
      var datasets = b.series.map(function (se, i) {
        var col = pal[i % pal.length];
        if (dough) return { label: se.name, data: se.values, backgroundColor: b.labels.map(function (_, j) { return pal[j % pal.length]; }), borderColor: cardBg, borderWidth: 2 };
        var ds = { label: se.name, data: se.values, borderColor: col, backgroundColor: col, tension: 0.25, borderWidth: 2, pointRadius: 2, spanGaps: false };
        // a point between two gaps would otherwise vanish: make it visible
        if (type === "line") ds.pointRadius = function (c) {
          var d = c.dataset.data, i = c.dataIndex;
          return (i === 0 || d[i - 1] === null) && (i === d.length - 1 || d[i + 1] === null) ? 4 : 2;
        };
        return ds;
      });
      var horiz = isHorizontal(b), isDate = !dough && b.x_axis === "date";
      var shortDate = isDate ? dateFormatter(b.labels) : null, longDate = isDate ? dateFormatter(b.labels, { weekday: "short", year: "numeric" }) : null;
      var shown = isDate ? b.labels.map(shortDate) : b.labels;
      var stacked = b.chart === "stacked_bar";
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
        // printing (and PDF export) must not capture a half-drawn animation
        animation: isPrint() ? false : undefined,
        plugins: {
          legend: { display: dough || b.series.length > 1, position: "bottom", labels: { color: fg, usePointStyle: true, boxWidth: 8, boxHeight: 8 } },
          tooltip: { callbacks: {
            title: function (items) { return isDate && items.length ? longDate(b.labels[items[0].dataIndex]) : items.length ? items[0].label : ""; },
            label: function (c) {
              var name = dough ? c.label : c.dataset.label;
              if (c.raw === null || c.raw === undefined) return name + ": no data";
              var v = c.parsed && typeof c.parsed === "object" ? (horiz ? c.parsed.x : c.parsed.y) : c.parsed;
              return name + ": " + fmt.withUnit(v, b.unit);
            } } }
        }
      };
      var plugins = [];
      if (!dough) {
        // category axis: never rotated; thinned (line/date) or fully shown (horizontal) instead
        var cat = { stacked: stacked, grid: { color: line }, title: axisTitle(b.x_label, false),
          ticks: { color: muted, minRotation: 0, maxRotation: 0, autoSkip: !horiz, autoSkipPadding: 14 } };
        if (horiz) cat.ticks.callback = function (v) { return wrapLabel(shown[v], 18); };
        var val = { stacked: stacked, beginAtZero: type === "bar", grid: { color: line }, ticks: { color: muted, maxRotation: 0, callback: function (v) { return fmt.number(v); } }, title: axisTitle(b.y_label, true) };
        options.scales = horiz ? { x: val, y: cat } : { x: cat, y: val };
        if (horiz) options.indexAxis = "y";
        // hover anywhere in a category, so a null (no bar) still gets a "no data" tooltip
        options.interaction = { mode: "index", intersect: false, axis: horiz ? "y" : "x" };
        if (type === "bar") plugins.push(nullBarPlugin(horiz, stacked, pal, muted));
      } else options.cutout = "60%";
      // Chrome prints a canvas as an opaque image, so transparent pixels turn white in a PDF: a dark-brand page fills its own background in.
      if (doc.documentElement.hasAttribute("data-dark")) plugins.push({ id: "cardBg", beforeDraw: function (c) {
        var x = c.ctx; x.save(); x.globalCompositeOperation = "destination-over"; x.fillStyle = cardBg; x.fillRect(0, 0, c.width, c.height); x.restore();
      } });
      chart = new Chart(cv, { type: type, data: { labels: shown, datasets: datasets }, options: options, plugins: plugins });
    }
    state.work.push(loadLib("chart").then(function (Chart) {
      paint(Chart);
      state.redraws.push(function () { paint(Chart); });
      state.resizers.push(function () { if (chart) chart.resize(); });
    }, function () {
      box.remove();
      card.append(h("p", "muted", "Charts need internet access to load Chart.js; the numbers are shown as a table instead."));
      var cols = [{ key: "label", label: b.x_label || "Label", type: "text" }].concat(b.series.map(function (se, i) {
        return { key: "s" + i, label: se.name + (pctUnit(b.unit) ? (b.unit.slice(1).trim() ? " (" + b.unit.slice(1).trim() + ")" : "") : b.unit ? " (" + b.unit + ")" : ""), type: pctUnit(b.unit) ? "percent" : "number" };
      }));
      var rows = b.labels.map(function (l, j) {
        var r = { label: l };
        b.series.forEach(function (se, i) { r["s" + i] = se.values[j]; });
        return r;
      });
      card.append(buildTable(cols, rows, { sortable: false }));
    }));
    return s;
  };

  // ---- page ----
  function header(spec) {
    var hd = h("header", "page-head");
    hd.append(h("h1", "", spec.title));
    if (spec.summary) hd.append(h("p", "lede", spec.summary));
    if (spec.client) hd.append(h("p", "prepared", "Prepared for " + spec.client));
    var meta = [spec.date ? fmt.date(spec.date) : "", spec.author || "", spec.scope || ""].filter(Boolean).join(" · ");
    if (meta) hd.append(h("p", "meta", meta));
    return hd;
  }

  function render() {
    var main = doc.getElementById("kit-main") || doc.querySelector("main");
    if (!main) { main = doc.createElement("main"); doc.body.prepend(main); }
    main.replaceChildren();
    state = { redraws: [], resizers: [], work: [] };
    var el = doc.getElementById("spec"), spec;
    if (!el) { main.append(errorCard("Spec missing", [["#spec", 'no <script type="application/json" id="spec"> element'] ])); return Promise.resolve(); }
    try { spec = JSON.parse(el.textContent); }
    catch (e) { main.append(errorCard("Spec is not valid JSON", [["#spec", e.message]])); return Promise.resolve(); }

    var topErrs = validateSpec(spec);
    // the blocks array is checked per block below; only report top-level problems here
    if (topErrs.length) main.append(errorCard("Spec problem", topErrs.map(function (e) { return [e[0], e[1]]; })));
    if (!isObj(spec) || typeof spec.title !== "string") return Promise.resolve();
    doc.title = spec.title;
    main.append(header(spec));

    var blocks = Array.isArray(spec.blocks) ? spec.blocks : [];
    var hasSources = false;
    blocks.forEach(function (b, i) {
      var errs = validateBlock(b);
      if (errs.length) {
        main.append(errorCard("Block " + i + (isObj(b) && typeof b.type === "string" ? " (" + b.type + ")" : ""),
          errs.map(function (e) { return ["blocks[" + i + "]." + e[0], e[1]]; })));
        return;
      }
      if (b.type === "sources") hasSources = true;
      try { main.append(R[b.type](b)); }
      catch (e) { main.append(errorCard("Block " + i + " (" + b.type + ") failed to render", [["blocks[" + i + "]", String(e && e.message || e)]])); }
    });
    if (!hasSources && (spec.kind === "report" || spec.kind === "dashboard")) {
      var w = h("div", "card callout warn");
      w.append(h("b", "", "No sources"), doc.createTextNode("This " + spec.kind + " has no sources block, so its numbers cannot be traced. Add one."));
      main.append(w);
    }
    return Promise.all(state.work);
  }

  var Kit = { version: 1, render: render, validate: validateSpec, validateBlock: validateBlock, fmt: fmt, isDark: isDark, blockTypes: Object.keys(SCHEMA) };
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
  if (global.addEventListener) {
    global.addEventListener("beforeprint", function () {
      printing = true;
      doc.documentElement.setAttribute("data-print", "");
      state.redraws.forEach(function (f) { f(); });
      onPrintLayout();
    });
    global.addEventListener("afterprint", function () {
      printing = false;
      doc.documentElement.removeAttribute("data-print");
      state.redraws.forEach(function (f) { f(); });
      onPrintLayout();
    });
  }
  if (doc.getElementById("spec")) render();
})(typeof window !== "undefined" ? window : this);
