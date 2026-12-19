// The Dispatch screen: attach a screenshot, confirm, dispatch.
import type { Page } from "@playwright/test";
import { expect, test } from "./fixtures";

const sheet = (page: Page) => page.locator(".overlay .sheet");
const PNG = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==", "base64");

async function openDispatch(page: Page) {
  await page.goto("/#/dispatch");
  await expect(page.locator("select[aria-label=Agent] option").first()).toBeAttached();
  await expect(page.locator("select[aria-label=Project] option").first()).toBeAttached();
}

test("attach a screenshot, confirm, dispatch", async ({ page, control, guard }) => {
  // The stub dispatcher returns a window the fixture fleet does not have.
  guard.allow(/HTTP 404|status of 404/);
  await openDispatch(page);
  await page.getByPlaceholder("What should the agent do?").fill("the header overlaps the status bar");
  await page.locator("input[type=file]").setInputFiles({ name: "IMG_0001.png", mimeType: "image/png", buffer: PNG });
  await expect(page.locator(".thumb img")).toHaveCount(1);
  await page.getByRole("button", { name: "Review & send" }).tap();
  await expect(sheet(page)).toContainText("images: 1");
  await sheet(page).getByRole("button", { name: "Dispatch" }).tap();
  await expect(page.locator("#toasts .toast").first()).toHaveText("Dispatched");
  const actions = await control.waitForActions((a) => a.some((x) => x.kind === "dispatch"));
  const d = actions.find((x) => x.kind === "dispatch")!;
  expect(d.text).toMatch(/^the header overlaps the status bar\n\n\[Screenshot: \/.*\/uploads\/dispatch\/[0-9a-f]{32}\.png\]$/);
});

test("cancelling the confirm sheet uploads nothing and dispatches nothing", async ({ page, control }) => {
  await openDispatch(page);
  let uploads = 0;
  page.on("request", (r) => {
    if (r.url().includes("/v1/dispatch")) uploads++;
  });
  await page.getByPlaceholder("What should the agent do?").fill("x");
  await page.locator("input[type=file]").setInputFiles({ name: "a.png", mimeType: "image/png", buffer: PNG });
  await page.getByRole("button", { name: "Review & send" }).tap();
  await sheet(page).getByRole("button", { name: "Cancel" }).tap();
  expect(uploads).toBe(0);
  expect((await control.actions()).filter((a) => a.kind === "dispatch")).toHaveLength(0);
});

test("a screenshot can be removed before dispatching", async ({ page }) => {
  await openDispatch(page);
  await page.locator("input[type=file]").setInputFiles({ name: "a.png", mimeType: "image/png", buffer: PNG });
  await expect(page.locator(".thumb")).toHaveCount(1);
  await page.getByRole("button", { name: "Remove image" }).tap();
  await expect(page.locator(".thumb")).toHaveCount(0);
});

test("additional instructions reach the confirm sheet and the dispatch", async ({ page, control, guard }) => {
  guard.allow(/HTTP 404|status of 404/);
  await openDispatch(page);
  const box = page.getByLabel("Additional instructions");
  await expect(box).toBeHidden(); // collapsed by default
  await page.getByText("Additional instructions", { exact: true }).tap();
  await expect(box).toBeVisible();
  await page.getByPlaceholder("What should the agent do?").fill("fix the header");
  await box.fill("  Keep commits small.  ");
  await page.getByRole("button", { name: "Review & send" }).tap();
  await expect(sheet(page)).toContainText("additional instructions (system prompt):");
  await expect(sheet(page)).toContainText("Keep commits small.");
  await sheet(page).getByRole("button", { name: "Dispatch" }).tap();
  await expect(page.locator("#toasts .toast").first()).toHaveText("Dispatched");
  const actions = await control.waitForActions((a) => a.some((x) => x.kind === "dispatch"));
  expect(actions.find((x) => x.kind === "dispatch")!.instructions).toBe("Keep commits small.");
});

test("no instructions typed: the sheet has no instructions block", async ({ page }) => {
  await openDispatch(page);
  await page.getByPlaceholder("What should the agent do?").fill("x");
  await page.getByRole("button", { name: "Review & send" }).tap();
  await expect(sheet(page)).not.toContainText("additional instructions");
});

test("skip code review is offered for orchestrators only and is sent", async ({ page, control, guard }) => {
  guard.allow(/HTTP 404|status of 404/);
  await openDispatch(page);
  const skip = page.getByLabel("Skip code review");
  await expect(skip).toBeHidden();
  await page.locator("select[aria-label=Agent]").selectOption("lead");
  await expect(skip).toBeVisible();
  await skip.check();
  await page.getByPlaceholder("What should the agent do?").fill("small task");
  await page.getByRole("button", { name: "Review & send" }).tap();
  await expect(sheet(page)).toContainText("code review: skipped");
  await sheet(page).getByRole("button", { name: "Dispatch" }).tap();
  const actions = await control.waitForActions((a) => a.some((x) => x.kind === "dispatch"));
  expect(actions.find((x) => x.kind === "dispatch")!.skip_review).toBe(true);
});

test("agents list the chosen project's own first, then global", async ({ page }) => {
  await openDispatch(page);
  const project = page.locator("select[aria-label=Project]");
  await project.selectOption("/fixture/shop");
  const groups = page.locator("select[aria-label=Agent] optgroup");
  await expect(groups).toHaveCount(2);
  await expect(groups.nth(0)).toHaveAttribute("label", "shop");
  await expect(groups.nth(0).locator("option")).toHaveText(["reviewer"]);
  await expect(groups.nth(1)).toHaveAttribute("label", "global");
  // Project agents lead the list but are never preselected.
  const agent = page.locator("select[aria-label=Agent]");
  await expect(agent).toHaveValue("go-engineer");
  await agent.selectOption("reviewer");
  await project.selectOption("/fixture/blog");
  // Another project's agent is neither listed nor kept selected.
  await expect(page.locator("select[aria-label=Agent] optgroup")).toHaveCount(0);
  await expect(agent.locator("option[value=reviewer]")).toHaveCount(0);
  await expect(agent).toHaveValue("go-engineer");
});

test("harness picker: codex hides the backend and Claude aliases, and is sent", async ({ page, control, guard }) => {
  guard.allow(/HTTP 404|status of 404/);
  await openDispatch(page);
  const harness = page.getByRole("group", { name: "Harness" });
  // The agent's own harness is starred; the chip text says nothing more.
  const claude = harness.getByRole("button", { name: "claude, default", exact: true });
  await expect(claude).toHaveAttribute("aria-pressed", "true");
  await expect(claude).toHaveText("claude ★");
  await expect(harness.getByRole("button", { name: "codex", exact: true })).toHaveText("codex");
  // pi is not installed on the dev server: disabled, with its note (said once).
  const pi = harness.getByRole("button", { name: "pi, not installed", exact: true });
  await expect(pi).toBeDisabled();
  await expect(pi).toHaveText("pi");
  await expect(page.locator(".launch-opts")).toContainText("pi not installed: install pi or pick claude");
  await expect(page.locator("select[aria-label=Model] option[value=opus]")).toHaveCount(1);

  await harness.getByRole("button", { name: "codex" }).tap();
  await expect(page.getByRole("group", { name: "Backend" }).getByRole("button", { name: "anthropic" })).toBeDisabled();
  await expect(page.locator(".launch-opts")).toContainText("Not used on codex: billed through the codex login");
  await expect(page.locator("select[aria-label=Model] option[value=opus]")).toHaveCount(0);

  await page.getByPlaceholder("What should the agent do?").fill("port the parser");
  await page.getByRole("button", { name: "Review & send" }).tap();
  await expect(sheet(page)).toContainText("harness: codex");
  await expect(sheet(page)).not.toContainText("backend:");
  await sheet(page).getByRole("button", { name: "Dispatch" }).tap();
  const actions = await control.waitForActions((a) => a.some((x) => x.kind === "dispatch"));
  const d = actions.find((x) => x.kind === "dispatch")!;
  expect(d.harness).toBe("codex");
  expect(d.backend ?? "").toBe("");
});

test("harness picker: a codex agent defaults to codex and sends claude when switched back", async ({ page, control, guard }) => {
  guard.allow(/HTTP 404|status of 404/);
  await openDispatch(page);
  await page.locator("select[aria-label=Project]").selectOption("/fixture/shop");
  await page.locator("select[aria-label=Agent]").selectOption("reviewer");
  const harness = page.getByRole("group", { name: "Harness" });
  // codex is the agent's own, so it carries the star and claude does not.
  await expect(harness.getByRole("button", { name: "codex, default", exact: true })).toHaveAttribute("aria-pressed", "true");
  await expect(harness.getByRole("button", { name: "claude", exact: true })).toHaveText("claude");
  await expect(page.locator("select[aria-label=Model]")).toHaveValue("gpt-5.5");
  await harness.getByRole("button", { name: "claude" }).tap();
  await page.getByPlaceholder("What should the agent do?").fill("review it");
  await page.getByRole("button", { name: "Review & send" }).tap();
  await expect(sheet(page)).toContainText("harness: claude");
  await sheet(page).getByRole("button", { name: "Dispatch" }).tap();
  const actions = await control.waitForActions((a) => a.some((x) => x.kind === "dispatch"));
  expect(actions.find((x) => x.kind === "dispatch")!.harness).toBe("claude");
});

test("harness picker: a template's Claude model on a codex agent falls back to codex's default", async ({ page, control, guard }) => {
  guard.allow(/HTTP 404|status of 404/);
  // Seeding templates swaps the fleet for the "sched" project; porter is a
  // global agent whose own harness is codex.
  await control.seedSchedules({ templates: [{ name: "port", agent: "porter", model: "opus", prompt: "Port the parser." }] });
  await openDispatch(page);
  await page.locator("select[aria-label=Template]").selectOption("port");
  await expect(page.locator("select[aria-label=Agent]")).toHaveValue("porter");
  await expect(page.getByRole("group", { name: "Harness" }).getByRole("button", { name: "codex" })).toHaveAttribute("aria-pressed", "true");
  await expect(page.locator("select[aria-label=Model]")).toHaveValue("gpt-5.5");
  await page.getByRole("button", { name: "Review & send" }).tap();
  await expect(sheet(page)).not.toContainText("opus");
  await sheet(page).getByRole("button", { name: "Dispatch" }).tap();
  await expect(page.locator("#toasts .toast").first()).toHaveText("Dispatched");
  const actions = await control.waitForActions((a) => a.some((x) => x.kind === "dispatch"));
  const d = actions.find((x) => x.kind === "dispatch")!;
  expect(d.model ?? "").toBe("");
  expect(d.harness ?? "").toBe("");
});

test("harness picker: an uninstalled default harness shows pressed with its note, and claude can be picked", async ({ page }) => {
  await openDispatch(page);
  await page.locator("select[aria-label=Agent]").selectOption("lead");
  const harness = page.getByRole("group", { name: "Harness" });
  const pi = harness.getByRole("button", { name: "pi, default, not installed", exact: true });
  await expect(pi).toHaveAttribute("aria-pressed", "true");
  await expect(pi).toHaveText("pi ★");
  await expect(page.locator(".launch-opts")).toContainText("pi not installed: install pi or pick claude");
  await harness.getByRole("button", { name: "claude" }).tap();
  await expect(harness.getByRole("button", { name: "claude" })).toHaveAttribute("aria-pressed", "true");
  // Once another harness is picked, the uninstalled one is disabled.
  await expect(pi).toBeDisabled();
});

test("harness picker: a harness uninstalled since the sheet loaded is refused, disabled and explained", async ({ page, control, guard }) => {
  guard.allow(/HTTP 409|status of 409/);
  const note = "codex not installed: install Codex CLI or pick claude";
  // codex goes away after the sheet loaded: the server refuses the dispatch,
  // and from then on lists codex as not installed. The page's fetch is
  // wrapped (page.route does not see requests once the service worker
  // controls the page).
  await page.addInitScript((note: string) => {
    let gone = false;
    const real = window.fetch.bind(window);
    window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), location.href);
      if (url.pathname === "/v1/dispatch" && init?.method === "POST") {
        gone = true;
        return new Response(JSON.stringify({ error: note, code: "harness_not_installed" }), { status: 409, headers: { "Content-Type": "application/json" } });
      }
      const res = await real(input, init);
      if (!gone || url.pathname !== "/v1/launch-options") return res;
      const body = await res.json();
      for (const e of body.harnesses) if (e.name === "codex") Object.assign(e, { installed: false, note });
      return new Response(JSON.stringify(body), { status: res.status, headers: { "Content-Type": "application/json" } });
    };
  }, note);
  await openDispatch(page);
  const harness = page.getByRole("group", { name: "Harness" });
  await harness.getByRole("button", { name: "codex", exact: true }).tap();
  const box = page.getByPlaceholder("What should the agent do?");
  await box.fill("port the parser");
  await page.locator("input[type=file]").setInputFiles({ name: "a.png", mimeType: "image/png", buffer: PNG });
  await expect(page.locator(".thumb")).toHaveCount(1);
  await page.getByRole("button", { name: "Review & send" }).tap();
  await sheet(page).getByRole("button", { name: "Dispatch" }).tap();

  const alert = page.locator(".launch-opts [role=alert]");
  await expect(alert).toHaveText(note);
  const codex = harness.getByRole("button", { name: "codex, not installed", exact: true });
  await expect(codex).toBeDisabled();
  await expect(codex).toHaveAttribute("aria-pressed", "false");
  // The reason is said once, as the alert, not again as a plain note.
  await expect(page.locator(".launch-opts .harness-note", { hasText: note })).toHaveCount(1);
  // The rest of the form is untouched.
  await expect(box).toHaveValue("port the parser");
  await expect(page.locator(".thumb")).toHaveCount(1);
  await expect(page.locator("#toasts .toast")).toHaveCount(0);
  expect((await control.actions()).filter((a) => a.kind === "dispatch")).toHaveLength(0);

  // Picking another harness clears the alert.
  await harness.getByRole("button", { name: "claude, default", exact: true }).tap();
  await expect(alert).toHaveCount(0);
});
