// A paired host's rows through the laptop: the host chip, host-qualified
// window routes, proxied replies, and host approvals answered from the phone.
import type { Page } from "@playwright/test";
import { expect, openFleet, test } from "./fixtures";

const MEDIA = "agentctl-media";
const sheet = (page: Page) => page.locator(".overlay .sheet");

/** remoteRow is homelab's row for a window (its IDs repeat the laptop's). */
function remoteRow(page: Page, id: string) {
  return page.locator(`.fleet a.win[href="#/w/homelab%3A${MEDIA}/${encodeURIComponent(id)}"]`);
}

test.beforeEach(async ({ control }) => {
  await control.setRemote(true);
});

test("homelab's group is listed after the laptop's, with a host chip on the group", async ({ page }) => {
  await openFleet(page);
  const group = page.locator(".fleet section.group.remote");
  await expect(group).toHaveCount(1);
  await expect(group.locator("h2")).toHaveText("media");
  await expect(group.locator(".group-head .host-chip")).toHaveText("homelab");
  await expect(page.locator(".fleet section.group h2")).toHaveText(["shop", "blog", "hub", "media"]);
  // No launching, sweeping or reordering into a host's group from here.
  await expect(group.locator(".group-add, .group-sweep")).toHaveCount(0);
  // The header names the host: its rows carry no host chip.
  await expect(remoteRow(page, "@12").locator(".win-chips .host-chip")).toHaveCount(0);
  // Window IDs repeat between machines: the laptop's @12 is not homelab's.
  await expect(remoteRow(page, "@12")).toHaveClass(/\bworking\b/);
  await expect(remoteRow(page, "@13")).toHaveClass(/\bblocked\b/);
  await expect(page.locator(`.fleet a.win[href="#/w/agentctl-shop/%4012"]`)).toHaveClass(/\bwaiting\b/);
});

test("an offline host's rows say they are last known and offer no swipe-to-close", async ({ page, control }) => {
  await openFleet(page);
  const group = page.locator(".fleet section.group.remote");
  // Live: the finished row closes by swipe, as a local one does.
  await expect(remoteRow(page, "@14").locator("xpath=../..")).toHaveClass(/\bswipe\b/);
  await control.setRemote(true, true);
  await expect(group).toHaveClass(/\bhost-stale\b/);
  await expect(group.locator(".group-head .host-chip")).toContainText(/^homelab · offline for /);
  await expect(group.locator(".host-note")).toHaveText("Last known rows: not updating from this host.");
  await expect(remoteRow(page, "@14")).toBeVisible();
  await expect(group.locator(".swipe")).toHaveCount(0);
  // The row stays opaque (only its content dims), so nothing red shows through.
  await expect(remoteRow(page, "@14").locator("xpath=..")).toHaveCSS("opacity", "1");
});

test("a remote window opens through the laptop and a reply reaches the host", async ({ page, control }) => {
  await page.goto(`/#/w/homelab%3A${MEDIA}/%4014`);
  await expect(page.locator(".pane")).toBeVisible();
  await expect(page.locator(".win-where")).toContainText("on homelab");
  await page.locator(".actions textarea").fill("thanks, merge it");
  await page.getByRole("button", { name: "Send reply" }).tap();
  await expect(page.locator("#toasts .toast").first()).toHaveText("Sent");
  await expect.poll(async () => (await control.remoteActions()).filter((a) => a.kind === "reply")).toEqual([
    { kind: "reply", session: MEDIA, window: "@14", pane: "%14", text: "thanks, merge it" },
  ]);
  // Nothing happened on the laptop.
  expect(await control.actions()).toEqual([]);
});

test("a host's approval says where it waits and is answered through the laptop", async ({ page, control }) => {
  await openFleet(page);
  const id = await control.openRemoteApproval({ session: MEDIA, window_id: "@13", asking_agent: "test-writer", command: "rm -rf testdata/cache" });
  const banner = page.locator("a.approval-banner");
  await expect(banner).toHaveText("1 approval waiting");
  await expect(banner).toHaveAttribute("href", `#/approvals/homelab%3A${id}`);
  await banner.tap();
  const card = page.locator("section.approval");
  await expect(card.locator(".approval-head strong")).toHaveText("test-writer wants to run a command on homelab");
  await expect(card.getByRole("link", { name: "test-writer" })).toHaveAttribute("href", `#/w/homelab%3A${MEDIA}/%4013`);
  await card.getByRole("button", { name: "Approve…" }).tap();
  await expect(sheet(page)).toContainText("rm -rf testdata/cache");
  await sheet(page).locator(".row button").last().tap();
  await expect(page.locator("#toasts .toast").first()).toHaveText("Approved");
  await expect.poll(async () => (await control.remoteActions()).filter((a) => a.kind === "approval")).toEqual([
    { kind: "approval", session: MEDIA, window: "@13", id, decision: "allow", device: "e2e-phone" },
  ]);
  // The laptop keeps no history of a host's approvals: the page says what this phone did, with no lookup (no 404).
  await expect(page.locator(".approvals")).toContainText("You approved this. It is no longer waiting.");
});
