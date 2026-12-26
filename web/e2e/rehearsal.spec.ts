import { writeFileSync } from "node:fs";
import { expect, test, type Locator } from "@playwright/test";

// The seven steps of "60 seconds" in docs/DEMO.md, in their order and by what is
// written on the buttons. rehearse.mjs adds the time that talking needs.
// Nobody presses a button that is still grey. Playwright would, and scrolls the page when it tries again.
const skip = async (button: Locator) => { await expect(button).toBeEnabled(); await button.click(); };

test("the demonstration works as it is written down", async ({ page }) => {
  const errors: string[] = [], tookMs: number[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("/");
  await expect(page.getByRole("button", { name: "Watch the race" })).toBeEnabled();
  const step = async (does: () => Promise<void>) => { const started = performance.now(); await does(); tookMs.push(Math.round(performance.now() - started)); };
  await step(async () => { await expect(page.locator(".the-seat")).toBeInViewport(); });
  await step(async () => {
    await page.getByRole("button", { name: "Watch the race" }).click();
    await skip(page.getByRole("button", { name: "Skip to outcome" }).first());
    await expect(page.getByRole("heading", { name: "One seat. Two confirmations." })).toBeInViewport();
  });
  await step(async () => { await expect(page.getByText("Oversold: 2 orders, 1 seat").first()).toBeInViewport(); });
  await step(async () => {
    await page.getByRole("button", { name: "Run with protection" }).click();
    await expect(page.getByText("Local live", { exact: true })).toBeVisible();
    await skip(page.getByRole("button", { name: "Skip to outcome" }).first());
    await expect(page.getByRole("heading", { name: "One seat. One order." })).toBeInViewport();
  });
  await step(async () => {
    await page.getByRole("button", { name: "Inspect the evidence" }).click();
    await expect(page.getByRole("dialog")).toContainText("Replies match the ledger");
    await page.getByRole("dialog").getByRole("button", { name: "Close" }).click();
  });
  const lab = page.locator("#break");
  await step(async () => {
    await page.getByRole("link", { name: "Break it" }).click();
    await lab.getByText("The payment worker is killed").click();
    await lab.getByRole("button", { name: "Run it live" }).click();
    await expect(lab.locator(".recorded")).toContainText("Live, a moment ago", { timeout: 25_000 });
    await skip(lab.getByRole("button", { name: "Skip to outcome" }));
  });
  await step(async () => { await expect(lab.locator(".drill-verdict")).toContainText("As promised"); });
  expect(errors).toEqual([]);
  if (process.env.RUSH_REHEARSAL) writeFileSync(process.env.RUSH_REHEARSAL, JSON.stringify({ tookMs }));
});
