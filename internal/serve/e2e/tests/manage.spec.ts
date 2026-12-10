// The Artifacts Manage view: search, select, bulk delete and rename.
import { expect, test, type ArtifactSpec } from "./fixtures";

const shop = { project: "shop", project_dir: "/fixture/shop", session: "agentctl-shop" };
const file = (name: string, body: string) => ({ files: { [name]: body }, entry: name });

const seed = (): ArtifactSpec[] => [
  { title: "Checkout mockup", description: "Big button", agent: "designer", ...shop, window_id: "@17", pin: true, revisions: [file("report.md", "# One")] },
  { title: "Cart numbers", agent: "go-engineer", ...shop, window_id: "@12", revisions: [file("report.md", "# Cart")] },
  { title: "Post draft", agent: "writer", project: "blog", project_dir: "/fixture/blog", session: "agentctl-blog", window_id: "@31", revisions: [file("notes.txt", "hello")] },
];

test("search filters, the hash keeps the query, and select-all-in-project feeds a bulk delete", async ({ page, control }) => {
  await control.seedArtifacts(seed());
  await page.goto("/#/artifacts");
  await page.getByRole("link", { name: "Manage" }).click();
  await expect(page).toHaveURL(/#\/artifacts\/manage$/);
  await expect(page.locator(".manage-row")).toHaveCount(3);
  await expect(page.locator(".manage-count")).toHaveText("3 shown");

  await page.getByLabel("Search artifacts").fill("button");
  await expect(page.locator(".manage-row")).toHaveCount(1);
  await expect(page.locator(".manage-count")).toHaveText("1 of 3 shown");
  await expect(page).toHaveURL(/manage\?q=button$/);
  await page.reload();
  await expect(page.getByLabel("Search artifacts")).toHaveValue("button");
  await expect(page.locator(".manage-row")).toHaveCount(1);
  await page.locator(".manage-meta").getByRole("button", { name: "Clear" }).click();
  await expect(page.locator(".manage-row")).toHaveCount(3);

  // Select the whole shop project (one pinned): the bar and the confirm say so.
  await page.getByLabel("Select all in shop").check();
  await expect(page.locator(".manage-selected")).toHaveText("2 selected");
  await page.locator(".manage-actions").getByRole("button", { name: "Delete" }).click();
  const sheet = page.locator(".sheet");
  await expect(sheet).toContainText("Delete 2 artifacts?");
  await expect(sheet).toContainText("1 is pinned");
  await expect(sheet).toContainText("Checkout mockup");
  await sheet.getByRole("button", { name: "Delete" }).click();
  await expect(page.locator(".toast")).toContainText("Deleted 2");
  await expect(page.locator(".manage-row")).toHaveCount(1);
  await expect(page.locator(".manage-row")).toContainText("Post draft");
  await expect(page.locator(".manage-actions")).toBeHidden();
});

test("a selection keeps only what the filter still shows", async ({ page, control }) => {
  await control.seedArtifacts(seed());
  await page.goto("/#/artifacts/manage");
  await page.getByLabel("Select all visible").check();
  await expect(page.locator(".manage-selected")).toHaveText("3 selected");
  await page.getByLabel("Search artifacts").fill("draft");
  await expect(page.locator(".manage-selected")).toHaveText("1 selected");
});

test("rename saves through the sheet and shows a validation error inline", async ({ page, control }) => {
  await control.seedArtifacts(seed());
  await page.goto("/#/artifacts/manage");
  await page.getByLabel("More actions for Post draft").click();
  await page.getByRole("button", { name: "Rename" }).click();
  const title = page.getByLabel("Title");
  await title.fill("");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.locator(".sheet-error")).toContainText("title");
  await title.fill("Post final");
  await page.getByLabel("Description").fill("Ready to publish");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.locator(".toast")).toContainText("Renamed");
  const row = page.locator(".manage-row", { hasText: "Post final" });
  await expect(row).toContainText("Ready to publish");
  await expect(page.locator(".manage-row", { hasText: "Post draft" })).toHaveCount(0);
});

test("a read-only device gets no Manage button and the manage route falls back to the list", async ({ page, control }) => {
  await control.seedArtifacts(seed());
  await page.route("**/healthz", async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    body.features = body.features.filter((f: string) => f !== "write" && f !== "artifact-bulk-delete" && f !== "artifact-edit");
    await route.fulfill({ response: res, json: body });
  });
  await page.goto("/#/artifacts");
  await expect(page.locator(".artifact-row")).toHaveCount(3);
  await expect(page.getByRole("link", { name: "Manage" })).toHaveCount(0);
  await page.goto("/#/artifacts/manage");
  await expect(page).toHaveURL(/#\/artifacts$/);
  await expect(page.locator(".artifact-row")).toHaveCount(3);
});
