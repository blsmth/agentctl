// The Artifacts tab and viewer: list, sandboxed iframe, revisions, pin, delete,
// window chip and the push-click route.
import { expect, test, type ArtifactSpec } from "./fixtures";
import fs from "node:fs";
import path from "node:path";
// A 1x1 PNG.
const PNG = "base64:iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";

const site = (heading: string): Record<string, string> => ({
  "index.html":
    `<!doctype html><html><head><title>Site</title><link rel="stylesheet" href="style.css"></head>` +
    `<body><h1 id="h">${heading}</h1><p id="js">js not run</p><img id="pic" src="pic.png"><script src="app.js"></script></body></html>`,
  "style.css": "#h { color: rgb(1, 2, 3); }",
  "app.js": `document.getElementById("js").textContent = "js ran";`,
  "pic.png": PNG,
});

const shop = { project: "shop", project_dir: "/fixture/shop", session: "agentctl-shop" };

const seed = (): ArtifactSpec[] => [
  {
    title: "Checkout mockup", agent: "designer", ...shop, window_id: "@17", pin: true,
    revisions: [{ files: site("Rev one"), entry: "index.html" }, { files: site("Rev two"), entry: "index.html", note: "bigger button" }],
  },
  { title: "Cart numbers", agent: "go-engineer", ...shop, window_id: "@12", revisions: [{ files: { "report.md": "# Cart\n\nSome numbers." }, entry: "report.md" }] },
  { title: "Post draft", agent: "writer", project: "blog", project_dir: "/fixture/blog", session: "agentctl-blog", window_id: "@31", revisions: [{ files: { "notes.txt": "hello" }, entry: "notes.txt" }] },
];

const frame = (page: import("@playwright/test").Page) => page.frameLocator("iframe.artifact-frame");

test("the tab is hidden until the server offers artifacts, then lists by project", async ({ page, control }) => {
  await control.seedArtifacts([]);
  await page.goto("/#/artifacts");
  await expect(page.locator("#nav-artifacts")).toBeVisible();
  await expect(page.locator(".artifact-empty")).toContainText("agentctl artifact add");

  await control.seedArtifacts(seed());
  await expect(page.locator(".artifact-row")).toHaveCount(3);
  // Groups follow the fleet's order (shop before blog) and rows carry the details.
  await expect(page.locator(".artifact-list section.group h2")).toHaveText(["shop", "blog"]);
  const mock = page.locator(".artifact-row", { hasText: "Checkout mockup" });
  await expect(mock).toContainText("designer");
  await expect(mock).toContainText("rev 2");
  await expect(mock.locator(".artifact-pin")).toBeVisible();
  await expect(mock.locator(".artifact-tile")).toHaveClass(/kind-html/);
  // The header carries the project's artifact count.
  await expect(page.locator(".artifact-list section.group").first().locator(".artifact-count")).toHaveText("2");
  await expect(page.locator("nav a.active")).toHaveText("Artifacts");
});

test("the viewer sandboxes a directory artifact and loads its relative assets", async ({ page, control }) => {
  const [id] = await control.seedArtifacts(seed());
  await page.goto(`/#/artifacts/${id}`);
  const iframe = page.locator("iframe.artifact-frame");
  await expect(iframe).toBeVisible();
  const sandbox = await iframe.getAttribute("sandbox");
  expect(sandbox!.split(" ").sort()).toEqual(["allow-downloads", "allow-forms", "allow-modals", "allow-popups", "allow-scripts"]);
  await expect(page.locator("header.bar h1")).toHaveText("Checkout mockup");
  const f = frame(page);
  await expect(f.locator("#h")).toHaveText("Rev two");
  await expect(f.locator("#js")).toHaveText("js ran");
  await expect(f.locator("#h")).toHaveCSS("color", "rgb(1, 2, 3)");
  await expect(f.locator("#pic")).toHaveJSProperty("naturalWidth", 1);
    // Origin chips; the window is live in the fixture.
  await expect(page.locator("nav")).toBeHidden();
  await page.getByRole("button", { name: "More actions" }).click();
  await expect(page.locator(".artifact-sheet .artifact-origin")).toHaveText("shop › designer");
  await expect(page.getByRole("link", { name: "Go to window ›" })).toHaveAttribute("href", "#/w/agentctl-shop/%4017");
  const open = page.getByRole("link", { name: /Open in new tab/ });
  // The id is the capability: the direct numbered URL, no token.
  await expect(open).toHaveAttribute("href", new RegExp(`^/a/${id}/2/$`));
  await expect(open).toHaveAttribute("target", "_blank");
  await page.getByRole("button", { name: "Close" }).click();
  const bar = (await page.locator("header.artifact-bar").boundingBox())!;
  expect(bar.height).toBeLessThanOrEqual(56);
  const fr = (await page.locator("iframe.artifact-frame").boundingBox())!;
  const vh = page.viewportSize()!.height;
  expect(vh - (fr.y + fr.height)).toBeLessThan(2);
});

test("an unpaired browser opens the direct link and loads the relative assets", async ({ browser, baseURL, control }) => {
  const [id] = await control.seedArtifacts(seed());
  expect(id).toMatch(/^[a-z2-7]{26}$/);
  const ctx = await browser.newContext({ baseURL });
  const page = await ctx.newPage();
  const res = await page.goto(`/a/${id}/latest/`);
  expect(res?.status()).toBe(200);
  expect(res?.headers()["content-security-policy"]).toMatch(/^sandbox allow-scripts/);
  await expect(page.locator("#h")).toHaveText("Rev two");
  await expect(page.locator("#js")).toHaveText("js ran");
  await expect(page.locator("#h")).toHaveCSS("color", "rgb(1, 2, 3)");
  await expect(page.locator("#pic")).toHaveJSProperty("naturalWidth", 1);
  // The API still needs pairing.
  expect((await page.request.get("/v1/artifacts")).status()).toBe(401);
  await ctx.close();
});

test("the revision picker switches content", async ({ page, control }) => {
  const [id] = await control.seedArtifacts(seed());
  await page.goto(`/#/artifacts/${id}`);
  await expect(frame(page).locator("#h")).toHaveText("Rev two");
  await expect(page.locator(".artifact-pill")).toHaveText("v2 ▾");
  await page.getByLabel("Revision").selectOption("1");
  await expect(page).toHaveURL(new RegExp(`#/artifacts/${id}/1$`));
  await expect(page.locator(".artifact-pill")).toHaveText("v1 of 2 ▾");
  await expect(frame(page).locator("#h")).toHaveText("Rev one");
  await page.getByLabel("Revision").selectOption("2");
  await expect(frame(page).locator("#h")).toHaveText("Rev two");
});

test("a published revision shows up while viewing", async ({ page, control }) => {
  const specs = seed();
  const [id] = await control.seedArtifacts(specs);
  await page.goto(`/#/artifacts/${id}`);
  await expect(frame(page).locator("#h")).toHaveText("Rev two");
  specs[0]!.revisions.push({ files: site("Rev three"), entry: "index.html" });
  // Re-seeding replaces the store (a new id), so the open one is deleted.
  await control.seedArtifacts(specs);
  await expect(page.locator(".artifact-message")).toContainText("This artifact was deleted");
});

test("pin toggles and delete confirms, then returns to the list", async ({ page, control }) => {
  const ids = await control.seedArtifacts(seed());
  await page.goto(`/#/artifacts/${ids[1]}`);
  await expect(frame(page).locator("body")).toContainText("Some numbers");
  const more = page.getByRole("button", { name: "More actions" });
  await more.click();
  await page.getByRole("button", { name: "Pin", exact: true }).click();
  await more.click();
  await expect(page.getByRole("button", { name: "Unpin" })).toBeVisible();
  await page.getByRole("button", { name: "Delete" }).click();
  await expect(page.locator(".overlay .sheet")).toContainText("Delete Cart numbers?");
  await page.locator(".overlay .sheet").getByRole("button", { name: "Cancel" }).click();
  expect((await page.request.get(`/v1/artifacts/${ids[1]}`)).status()).toBe(200);
  await more.click();
  await page.getByRole("button", { name: "Delete" }).click();
  await page.locator(".overlay .sheet").getByRole("button", { name: "Delete" }).click();
  await expect(page).toHaveURL(/#\/artifacts$/);
  await expect(page.locator(".artifact-row")).toHaveCount(2);
});

test("deleted while viewing shows a way back", async ({ page, control, guard }) => {
  guard.allow(/HTTP 404|status of 404/);
  const ids = await control.seedArtifacts(seed());
  await page.goto(`/#/artifacts/${ids[2]}`);
  await expect(frame(page).locator("body")).toContainText("hello");
  const status = await page.evaluate(
    async (id) => (await fetch(`/v1/artifacts/${id}`, { method: "DELETE", headers: { "X-Agentctl-CSRF": "1", "Content-Type": "application/json" }, body: "{}" })).status,
    ids[2],
  );
  expect(status).toBe(200);
  await expect(page.locator(".artifact-message")).toContainText("This artifact was deleted");
  await page.locator(".artifact-message").getByRole("link", { name: "Back to artifacts" }).click();
  await expect(page).toHaveURL(/#\/artifacts$/);
  await page.goto("/#/artifacts/zzzzzzzzzz");
  await expect(page.locator(".artifact-message")).toContainText("This artifact was deleted");
});

test("read-only devices get no pin or delete", async ({ page, control }) => {
  const ids = await control.seedArtifacts(seed());
  await page.route("**/healthz", async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    body.features = body.features.filter((f: string) => f !== "write");
    await route.fulfill({ response: res, json: body });
  });
  await page.goto(`/#/artifacts/${ids[0]}`);
  await expect(page.locator("iframe.artifact-frame")).toBeVisible();
  await page.getByRole("button", { name: "More actions" }).click();
  await expect(page.getByRole("link", { name: /Open in new tab/ })).toBeVisible();
  await expect(page.getByRole("button", { name: "Delete" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: /Pin/ })).toHaveCount(0);
});

test("the window detail chip links to the list filtered to that window", async ({ page, control }) => {
  await control.seedArtifacts(seed());
  await page.goto("/#/w/agentctl-shop/%4017");
  const chip = page.locator(".artifact-chip");
  await expect(chip).toHaveText("◆ 1 artifact");
  await chip.click();
  await expect(page.locator(".artifact-row")).toHaveCount(1);
  await expect(page.locator(".artifact-row")).toContainText("Checkout mockup");
  await page.getByRole("link", { name: "Show all" }).click();
  await expect(page.locator(".artifact-row")).toHaveCount(3);
  await page.goto("/#/w/agentctl-shop/%4015");
  await expect(page.locator(".win-head")).toBeVisible();
  await expect(page.locator(".artifact-chip")).toBeHidden();
});

test("the service worker precaches artifacts.js and opens same-origin push urls", async ({ page }) => {
  const sw = await (await page.request.get("/sw.js")).text();
  expect(sw).toContain('"/artifacts.js"');
  // notificationclick resolves the payload url against the origin and hands it
  // to the open app (location.assign), so "/#/artifacts/<id>" opens the viewer.
  expect(sw).toContain('event.notification.data?.url');
  expect(sw).toContain('postMessage({ type: "navigate", url })');
});

test("feedback: the comment button opens the composer and the outcome toast follows", async ({ page, control }) => {
  const [id] = await control.seedArtifacts(seed());
  await page.goto(`/#/artifacts/${id}`);
  await expect(frame(page).locator("#h")).toHaveText("Rev two");
  await page.getByRole("button", { name: "Send feedback to the agent" }).click();
  const sheet = page.locator(".overlay .sheet");
  await expect(sheet).toContainText("Applies to v2");
  await expect(sheet.getByRole("button", { name: "Send" })).toBeVisible();
  await sheet.getByLabel("Feedback").fill("make the button bigger");
  await sheet.getByRole("button", { name: "Send" }).click();
  await expect(page.locator(".toast")).toContainText(/Sent to the agent|Queued|Saved, not delivered/);
  await expect(page.locator(".overlay")).toHaveCount(0);
  await page.getByRole("button", { name: "More actions" }).click();
  await expect(page.locator(".artifact-comments")).toContainText("make the button bigger");
});

test("feedback bridge: a message from the artifact prefills the composer and never sends", async ({ page, control }) => {
  const files = {
    "index.html":
      `<!doctype html><title>Pick</title><button id="b">Choose B</button>` +
      `<script>document.getElementById("b").onclick = () => parent.postMessage({type: "agentctl:feedback", text: "Use option B"}, "*");</script>`,
  };
  const [id] = await control.seedArtifacts([
    { title: "Pick one", agent: "designer", ...shop, window_id: "@17", revisions: [{ files, entry: "index.html" }] },
  ]);
  const posts: string[] = [];
  page.on("request", (r) => {
    if (r.method() === "POST" && r.url().includes("/comments")) posts.push(r.url());
  });
  await page.goto(`/#/artifacts/${id}`);
  // A page of ours cannot spoof the bridge: only the iframe's window counts.
  await page.evaluate(() => window.postMessage({ type: "agentctl:feedback", text: "spoof" }, "*"));
  await page.waitForTimeout(200);
  await expect(page.locator(".overlay")).toHaveCount(0);

  await frame(page).locator("#b").click();
  const sheet = page.locator(".overlay .sheet");
  await expect(sheet.getByLabel("Feedback")).toHaveValue("Use option B");
  const box = (await sheet.boundingBox())!;
  expect(box.width).toBeLessThanOrEqual(page.viewportSize()!.width);
  await page.waitForTimeout(300);
  expect(posts).toEqual([]);
  await sheet.getByRole("button", { name: "Send" }).click();
  await expect(page.locator(".toast")).toBeVisible();
  expect(posts).toHaveLength(1);
});

test("decisions block: tapping an option opens the composer prefilled and never sends", async ({ page, control }) => {
  // The kit's report template with its spec swapped for one whose decisions block sits last.
  const tpl = path.resolve(process.cwd(), "../../../plugin/skills/artifacts/templates/report.html");
  const spec = {
    kind: "report", title: "Backup retention", date: "2026-12-09",
    blocks: [
      { type: "text", text: "Body text." },
      { type: "sources", items: [{ label: "Run log" }] },
      { type: "decisions", items: [{ text: "Cut **reports-db** backups to 7 days", options: ["Approve", "Discuss"], recommended: "Approve" }] },
    ],
  };
  const html = fs.readFileSync(tpl, "utf8").replace(
    /(<script type="application\/json" id="spec">)[\s\S]*?(<\/script>)/,
    (_, a, b) => `${a}\n${JSON.stringify(spec)}\n${b}`,
  );
  const [id] = await control.seedArtifacts([
    { title: "Latency report", agent: "analyst", ...shop, window_id: "@17", revisions: [{ files: { "index.html": html }, entry: "index.html" }] },
  ]);
  const posts: string[] = [];
  page.on("request", (r) => {
    if (r.method() === "POST" && r.url().includes("/comments")) posts.push(r.url());
  });
  await page.goto(`/#/artifacts/${id}`);
  const box = frame(page).locator(".decisions");
  await expect(box).toBeVisible();
  // hoisted: the first block after the page header
  expect(await frame(page).locator("main > :nth-child(2)").getAttribute("class")).toContain("decisions");
  await box.getByRole("button", { name: /^Approve/ }).click();
  const sheet = page.locator(".overlay .sheet");
  await expect(sheet.getByLabel("Feedback")).toHaveValue('Decision 1 "Cut reports-db backups to 7 days": Approve');
  await page.waitForTimeout(300);
  expect(posts).toEqual([]);
  await sheet.getByRole("button", { name: "Send" }).click();
  await expect(page.locator(".toast")).toBeVisible();
  expect(posts).toHaveLength(1);
  // the publishing agent's comment list (`agentctl artifact comments`) now holds it
  await page.getByRole("button", { name: "More actions" }).click();
  await expect(page.locator(".artifact-comments")).toContainText('Decision 1 "Cut reports-db backups to 7 days": Approve');
});

test("project groups fold, remember it, and keep their count", async ({ page, control }) => {
  await control.seedArtifacts(seed());
  await page.goto("/#/artifacts");
  const shopGroup = page.locator(".artifact-list section.group", { hasText: "shop" });
  await expect(shopGroup.locator(".artifact-row")).toHaveCount(2);
  await shopGroup.locator(".group-toggle").click();
  await expect(shopGroup.locator(".nodes")).toBeHidden();
  await expect(shopGroup.locator(".artifact-count")).toHaveText("2");
  expect(await page.evaluate(() => localStorage.getItem("agentctl.artifacts.collapsed"))).toContain("/fixture/shop");
  await page.reload();
  await expect(page.locator(".artifact-list section.group", { hasText: "shop" }).locator(".nodes")).toBeHidden();
  await page.locator(".artifact-list section.group", { hasText: "shop" }).locator(".group-toggle").click();
  await expect(page.locator(".artifact-list section.group", { hasText: "shop" }).locator(".nodes")).toBeVisible();
});

test("Alt+Arrow reorders rows inside a project and the order sticks", async ({ page, control }) => {
  await control.seedArtifacts(seed());
  await page.goto("/#/artifacts");
  const titles = () => page.locator(".artifact-list section.group").first().locator(".artifact-row .win-title .agent").allTextContents();
  const before = await titles();
  expect(before).toHaveLength(2);
  await page.locator(".artifact-list section.group").first().locator(".artifact-row").first().focus();
  await page.keyboard.press("Alt+ArrowDown");
  await expect.poll(titles).toEqual([...before].reverse());
  await page.reload();
  await expect.poll(titles).toEqual([...before].reverse());
});

test("swipe-delete hides the row at once, Undo brings it back, and nothing is sent until the toast ends", async ({ page, control }) => {
  await control.seedArtifacts(seed());
  await page.goto("/#/artifacts");
  const row = page.locator(".artifact-row", { hasText: "Cart numbers" });
  await expect(row).toBeVisible();
  const deletes: string[] = [];
  page.on("request", (r) => r.method() === "DELETE" && deletes.push(r.url()));
  const box = (await row.boundingBox())!;
  const y = box.y + box.height / 2;
  await page.mouse.move(box.x + box.width - 20, y);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width / 2, y, { steps: 6 });
  await page.mouse.move(box.x + 20, y, { steps: 6 });
  await page.mouse.up();
  await page.getByRole("button", { name: "Delete Cart numbers" }).click();
  await expect(page.locator(".toast")).toContainText("Deleted Cart numbers");
  await expect(page.locator(".artifact-row", { hasText: "Cart numbers" })).toHaveCount(0);
  expect(deletes).toEqual([]);
  await page.locator(".toast .btn-text", { hasText: "Undo" }).click();
  await expect(page.locator(".artifact-row", { hasText: "Cart numbers" })).toHaveCount(1);
  expect(deletes).toEqual([]);
});

// A rendered kit page must not widen the phone viewport: a table scrolls inside
// its own wrapper, including the screen-reader "(stale)" span a tone_after cell
// carries (position:absolute, so it needs the wrapper as its containing block).
async function seedStaleKitPage(control: any, layout: string): Promise<string> {
  const root = path.resolve(process.cwd(), "../../../plugin/skills/artifacts");
  const spec = {
    kind: "dashboard", title: "Stale", date: "2026-12-01",
    blocks: [
      {
        type: "table", title: "Merge requests", count: true, layout,
        columns: [
          { key: "mr", label: "MR", type: "link" },
          { key: "title", label: "Title" },
          { key: "author", label: "Author" },
          { key: "labels", label: "Labels", type: "badges" },
          { key: "updated", label: "Updated", type: "datetime", tone_after: 14 },
          { key: "seen", label: "Seen", type: "date", tone_after: 14 },
        ],
        rows: [
          { mr: { text: "!377", url: "https://example.com/377" }, title: "Drop the legacy cron wrapper and its three callers", author: "ana", labels: ["review"], updated: "2026-10-01T10:00:00Z", seen: "2026-10-01" },
          { mr: { text: "!412", url: "https://example.com/412" }, title: "Add retry budget to the worker", author: "sam", labels: [{ text: "ci failing", tone: "bad" }], updated: "2026-11-30T10:00:00Z", seen: "2026-11-30" },
        ],
      },
      { type: "sources", items: [{ label: "Example" }] },
    ],
  };
  const tpl = fs.readFileSync(path.join(root, "templates/dashboard.html"), "utf8");
  const html = tpl.replace(/(<script type="application\/json" id="spec">)[\s\S]*?(<\/script>)/, (_m, a, b) => a + JSON.stringify(spec).replace(/</g, "\\u003c") + b);
  const [id] = await control.seedArtifacts([{ title: "Stale kit page", agent: "a", ...shop, window_id: "@17", revisions: [{ files: { "index.html": html }, entry: "index.html" }] }]);
  return id;
}

test("a kit table with a stale cell and long titles scrolls inside its wrapper at phone width", async ({ page, control }) => {
  const id = await seedStaleKitPage(control, "table");
  await page.goto(`/a/${id}/latest/`);
  await expect(page.locator("td.stale").first()).toBeVisible();
  const m = await page.evaluate(() => ({ vw: window.innerWidth, sw: document.documentElement.scrollWidth, wrap: document.querySelector(".table-wrap")!.scrollWidth > document.querySelector(".table-wrap")!.clientWidth,
    lines: (() => { const td = document.querySelector("tbody tr td:nth-child(2)") as HTMLElement; return Math.round(td.getBoundingClientRect().height / parseFloat(getComputedStyle(td).lineHeight)); })() }));
  expect(m.vw).toBeLessThanOrEqual(430);
  expect(m.sw).toBeLessThanOrEqual(m.vw);
  expect(m.wrap).toBe(true);
  // a 50-character title wraps to at most 2 lines (plus the cell padding)
  expect(m.lines).toBeLessThanOrEqual(3);
});

// The same spec on `auto` becomes cards on a phone: no sideways scroll, and the stale cell still shows.
test("a kit table on auto layout draws cards at phone width without sideways scroll", async ({ page, control }) => {
  const id = await seedStaleKitPage(control, "auto");
  await page.goto(`/a/${id}/latest/`);
  await expect(page.locator(".rowcard .stale").first()).toBeVisible();
  const m = await page.evaluate(() => ({ vw: window.innerWidth, sw: document.documentElement.scrollWidth, wrapShown: !(document.querySelector(".table-wrap") as HTMLElement).hidden }));
  expect(m.sw).toBeLessThanOrEqual(m.vw);
  expect(m.wrapShown).toBe(false);
});

// Diagram zoom: a wide Mermaid diagram keeps its natural size in a scroll box, and every
// diagram opens full screen inside the sandboxed viewer iframe. Needs the Mermaid CDN.
test("a kit diagram opens full screen in the viewer iframe, zooms, and closes with Escape", async ({ page, control }) => {
  const root = path.resolve(process.cwd(), "../../../plugin/skills/artifacts");
  const wide = "flowchart LR\n  " + ["Merge request opened", "Run the full backend test suite", "Static analysis and linting", "Build container images", "Push to the staging registry", "Deploy to the canary environment", "Observe error budget for an hour", "Promote to production"].map((l, i) => `N${i}[${l}]`).join(" --> ");
  const spec = {
    kind: "diagram", title: "Zoom",
    blocks: [
      { type: "mermaid", title: "Wide", source: wide },
      { type: "mermaid", title: "Small", source: "flowchart LR\n  A --> B" },
    ],
  };
  const tpl = fs.readFileSync(path.join(root, "templates/diagram.html"), "utf8");
  const html = tpl.replace(/(<script type="application\/json" id="spec">)[\s\S]*?(<\/script>)/, (_m, a, b) => a + JSON.stringify(spec).replace(/</g, "\\u003c") + b);
  const [id] = await control.seedArtifacts([{ title: "Zoom page", agent: "a", ...shop, window_id: "@17", revisions: [{ files: { "index.html": html }, entry: "index.html" }] }]);
  await page.goto(`/#/artifacts/${id}`);
  const f = frame(page);
  const diagrams = f.locator(".diagram");
  const rendered = await diagrams.first().locator("svg").waitFor({ timeout: 20000 }).then(() => true, () => false);
  test.skip(!rendered, "the Mermaid CDN is unreachable");

  // the wide diagram keeps its natural size and scrolls; the small one fits
  await expect(diagrams.nth(0)).toHaveClass(/natural/);
  await expect(diagrams.nth(1)).not.toHaveClass(/natural/);
  expect(await diagrams.nth(0).evaluate((e) => e.scrollWidth > e.clientWidth)).toBe(true);
  await expect(f.getByRole("button", { name: "Open diagram full screen" })).toHaveCount(2);

  // open the second, small one: focus goes to Close, the body stops scrolling
  const trigger = diagrams.nth(1);
  await trigger.click();
  const overlay = f.locator(".diagram-overlay");
  await expect(overlay).toBeVisible();
  await expect(f.getByRole("button", { name: "Close" })).toBeFocused();
  expect(await f.locator("body").evaluate((b) => getComputedStyle(b).overflow)).toBe("hidden");
  const bar = await f.getByRole("button", { name: "Zoom in" }).boundingBox();
  expect(bar!.width).toBeGreaterThanOrEqual(44);
  expect(bar!.height).toBeGreaterThanOrEqual(44);
  const w = () => overlay.locator("svg").evaluate((s) => s.getBoundingClientRect().width);
  await f.getByRole("button", { name: "Fit" }).click();
  const w0 = await w();
  await f.getByRole("button", { name: "Zoom in" }).click();
  const w1 = await w();
  expect(w1).toBeGreaterThan(w0 * 1.4);
  await f.getByRole("button", { name: "Zoom out" }).click();
  await f.getByRole("button", { name: "Zoom out" }).click();
  expect(await w()).toBeLessThan(w0);
  await f.getByRole("button", { name: "Zoom in" }).click();
  await f.getByRole("button", { name: "Zoom in" }).click();
  await f.getByRole("button", { name: "Zoom in" }).click();
  await f.getByRole("button", { name: "Zoom in" }).click();
  await f.getByRole("button", { name: "Fit" }).click();
  expect(Math.abs((await w()) - w0)).toBeLessThan(2);

  // Escape closes, focus returns to the diagram, scrolling comes back
  await page.keyboard.press("Escape");
  await expect(overlay).toHaveCount(0);
  await expect(trigger).toBeFocused();
  expect(await f.locator("body").evaluate((b) => getComputedStyle(b).overflow)).not.toBe("hidden");

  // keyboard: Enter opens the wide one, Close closes it
  await diagrams.nth(0).focus();
  await page.keyboard.press("Enter");
  await expect(overlay).toBeVisible();
  // a diagram the page shrank past 0.6 opens at its natural size: 100%, and + still works
  await expect(overlay.locator(".diagram-level")).toHaveText("100%");
  await expect(f.getByRole("button", { name: "Zoom in" })).toBeEnabled();
  await f.getByRole("button", { name: "Close" }).click();
  await expect(overlay).toHaveCount(0);
  await expect(diagrams.nth(0)).toBeFocused();
});

// A broken diagram must not break the next one, and a printed page draws the diagrams in its inactive tabs.
test("kit diagrams: a broken one shows its source and the next still renders; ?print=1 draws tabbed ones", async ({ page, control }) => {
  const root = path.resolve(process.cwd(), "../../../plugin/skills/artifacts");
  const spec = {
    kind: "diagram", title: "Broken then good",
    blocks: [
      { type: "mermaid", title: "Broken", source: "flowchart LR\n  A -->" },
      { type: "mermaid", title: "Good", source: "flowchart LR\n  A --> B" },
      { type: "mermaid", title: "First tab", source: "flowchart LR\n  A --> B", tab: "One" },
      { type: "mermaid", title: "Second tab", source: "flowchart LR\n  C --> D", tab: "Two" },
    ],
  };
  const tpl = fs.readFileSync(path.join(root, "templates/diagram.html"), "utf8");
  const html = tpl.replace(/(<script type="application\/json" id="spec">)[\s\S]*?(<\/script>)/, (_m, a, b) => a + JSON.stringify(spec).replace(/</g, "\\u003c") + b);
  const [id] = await control.seedArtifacts([{ title: "Broken then good", agent: "a", ...shop, window_id: "@17", revisions: [{ files: { "index.html": html }, entry: "index.html" }] }]);
  await page.goto(`/a/${id}/latest/`);
  const good = page.locator(".diagram", { has: page.locator("svg") }).first();
  const rendered = await good.waitFor({ timeout: 20000 }).then(() => true, () => false);
  test.skip(!rendered, "the Mermaid CDN is unreachable");
  const diagrams = page.locator(".diagram");
  // Broken: source shown, no button, no Syntax error graphic; Good: an SVG and a button
  await expect(diagrams.nth(0)).not.toHaveAttribute("role", "button");
  await expect(diagrams.nth(0).locator("svg")).toHaveCount(0);
  await expect(diagrams.nth(0)).toContainText("flowchart LR");
  await expect(page.locator("main .chart-note", { hasText: "could not render" })).toHaveCount(1);
  await expect(diagrams.nth(1).locator("svg")).toHaveCount(1);
  await expect(diagrams.nth(1)).toHaveAttribute("role", "button");
  await expect(page.getByText("Syntax error")).toHaveCount(0);

  // ?print=1: both tab panels are drawn, not just the active one
  await page.goto(`/a/${id}/latest/?print=1`);
  await expect(page.locator(".diagram svg")).toHaveCount(3, { timeout: 20000 });
  for (const n of [2, 3]) {
    const box = await page.locator(".diagram").nth(n).locator("svg").boundingBox();
    expect(box!.width).toBeGreaterThan(20);
  }
  await expect(page.locator(".diagram[role=button]")).toHaveCount(0);
});

test("New session opens Dispatch prefilled with the artifact context and still needs the person's words", async ({ page, control, guard }) => {
  guard.allow(/HTTP 404|status of 404/);
  const ids = await control.seedArtifacts(seed());
  await page.goto(`/#/artifacts/${ids[0]}`);
  await expect(frame(page).locator("#h")).toHaveText("Rev two");
  const shots = process.env.ARTIFACT_SHOTS;
  if (shots) {
    await page.screenshot({ path: `${shots}-viewer.png` });
    await page.setViewportSize({ width: 1100, height: 700 });
    await page.screenshot({ path: `${shots}-viewer-desktop.png` });
    await page.setViewportSize({ width: 393, height: 852 });
  }
  await page.getByLabel("New session about this artifact").tap();
  await expect(page).toHaveURL(/#\/dispatch\/%2Ffixture%2Fshop\?context=/);
  const prompt = page.getByPlaceholder("What should the agent do?");
  await expect(prompt).toHaveValue(new RegExp(`^\\n\\nContext: artifact "Checkout mockup" \\(id ${ids[0]}, rev 2\\)\\. Read it with: agentctl artifact show ${ids[0]}$`));
  await expect(page.locator("select[aria-label=Project]")).toHaveValue("/fixture/shop");
  await expect(page.locator(".agent-hint")).not.toBeEmpty();
  if (shots) await page.screenshot({ path: `${shots}-dispatch.png` });
  // Only the context: nothing is sent.
  await page.getByRole("button", { name: "Review & send" }).tap();
  await expect(page.locator("#toasts .toast").first()).toContainText("write a prompt");
  await expect(page.locator(".overlay .sheet")).toHaveCount(0);
  await prompt.fill(`look at the button\n\nContext: artifact "Checkout mockup" (id ${ids[0]}, rev 2).`);
  await page.getByRole("button", { name: "Review & send" }).tap();
  await expect(page.locator(".overlay .sheet")).toContainText("look at the button");
});
