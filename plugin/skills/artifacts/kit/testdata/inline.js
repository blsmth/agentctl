// Adversarial checks for the inline subset (**bold**, `code`, [label](url)) in
// kit.js, run with a stub DOM: every node is built with textContent, nothing
// ever sets innerHTML, and a link survives only with an http(s) url. Prints a
// JSON array of failure messages (empty when all pass). Usage: node inline.js <kit.js>
"use strict";
const fs = require("fs");
const vm = require("vm");

function node(tag) {
  const n = { tag, children: [], attrs: {}, className: "", href: "", target: "", rel: "" };
  let text = "";
  Object.defineProperty(n, "textContent", { get: () => text, set: (v) => { text = String(v); } });
  Object.defineProperty(n, "innerHTML", { set: () => { throw new Error("innerHTML was set on <" + tag + ">"); } });
  n.append = (...kids) => { n.children.push(...kids); };
  n.setAttribute = (k, v) => { n.attrs[k] = v; };
  n.classList = { add() {} };
  return n;
}
const doc = {
  getElementById: () => null,
  createElement: (t) => node(t),
  createTextNode: (t) => ({ tag: "#text", textContent: String(t) }),
};
const sandbox = { window: { document: doc } };
vm.createContext(sandbox);
vm.runInContext(fs.readFileSync(process.argv[2], "utf8"), sandbox);
const Kit = sandbox.window.Kit;

const bad = [];
function flat(n, out) { out.push(n); (n.children || []).forEach((c) => flat(c, out)); return out; }
function render(s) { const root = node("div"); Kit.inline(root, s); return flat(root, []).slice(1); }
function expect(name, ok) { if (!ok) bad.push(name); }

const tags = (s) => render(s).map((n) => n.tag).join(",");

// markup in the text is text: no element other than the inline ones is ever created
for (const s of ["<script>alert(1)</script>", "<img src=x onerror=alert(1)>", "**<script>x</script>**", "`<b>x</b>`", "[<img onerror=x>](https://a.com)"]) {
  const made = render(s).map((n) => n.tag);
  expect("only inline elements for " + s, made.every((t) => ["#text", "strong", "code", "a"].includes(t)));
}
const label = render("[<img onerror=x>](https://a.com)").find((n) => n.tag === "a");
expect("link label is textContent", label && label.textContent === "<img onerror=x>");
expect("link opens safely", label && label.target === "_blank" && label.rel === "noopener noreferrer" && label.href === "https://a.com");
const quoteHref = render('[x](https://a.com/"onmouseover="alert(1))').find((n) => n.tag === "a");
expect("quotes stay in the href", quoteHref && quoteHref.href === 'https://a.com/"onmouseover="alert(1');
expect("no attribute injection", quoteHref && Object.keys(quoteHref.attrs).length === 0);

// non-http(s) targets are validation errors and never become anchors
for (const s of ["[x](javascript:alert(1))", "[x](JAVASCRIPT:1)", "[x](data:text/html,<script>1</script>)", "[x](//evil.com)", "[x](/rel)", "[x](ftp://a)", "[x](vbscript:x)", "[x]()"]) {
  if (s === "[x]()") { expect("empty url is an error", Kit.inlineProblem(s) !== "" || !tags(s).includes("a")); continue; }
  expect("rejects " + s, Kit.inlineProblem(s) !== "");
  expect("no anchor for " + s, !tags(s).split(",").includes("a"));
}
expect("http link is fine", Kit.inlineProblem("[x](http://a.com)") === "" && Kit.inlineProblem("[x](https://a.com)") === "");

// markers do not nest: a link inside bold or code is literal text, so it cannot smuggle a url past validation
expect("bold hides a link", tags("**[x](javascript:1)**") === "strong" && Kit.inlineProblem("**[x](javascript:1)**") === "");
expect("code hides a link", tags("`[x](javascript:1)`") === "code" && Kit.inlineProblem("`[x](javascript:1)`") === "");
const nested = Kit.inlineTokens("**a `b` c**");
expect("nested markers stay literal inside bold", nested.length === 1 && nested[0].t === "b" && nested[0].s === "a `b` c");

// unclosed and odd markers render literally, as one text run
for (const s of ["**a", "`a", "[a](b", "[a]", "[a] (b)", "****", "``", "**a*", "a ** b", "[](https://a.com)", "[x]( https://a.com )", "[a\nb](https://a.com)"]) {
  const t = Kit.inlineTokens(s);
  expect("literal: " + JSON.stringify(s), t.length === 1 && t[0].t === "text" && t[0].s === s);
}
// ...and mixed with real markup around them
const mixed = Kit.inlineTokens("a **b** c `d` e [f](https://g.com) **h");
expect("mixed", JSON.stringify(mixed.map((t) => t.t)) === JSON.stringify(["text", "b", "text", "code", "text", "a", "text"]));
expect("mixed tail is literal", mixed[mixed.length - 1].s === " **h");

// markers never span a line break: render and validation scan the same lines
{
  const ml = (s) => { const r = node("div"); Kit.inline(r, s); return r.children.map((n) => n.tag + ":" + n.textContent).join("|"); };
  expect("code does not span lines", !ml("`a\n`[x](javascript:1)`").split("|").some((p) => p.startsWith("code:") && p.includes("\n")));
  expect("bold does not span lines", ml("**a\n**[x](https://ok.com)**") === "#text:**a|#text:\n|strong:[x](https://ok.com)|#text:**");
  expect("newline kept between lines", ml("a\nb") === "#text:a|#text:\n|#text:b");
}

process.stdout.write(JSON.stringify(bad));
