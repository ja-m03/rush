import { expect, test } from "@playwright/test";
import { lateSale } from "../../scripts/client.mjs";

test("a delayed payment is found on the chart, then by its trace, then on its seat", async ({ page, baseURL }) => {
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => { if (m.type() === "error") errors.push(m.text()); });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("/#watch");
  const section = page.locator("#watch");
  await expect(section.locator(".ops")).toBeVisible({ timeout: 10_000 });
  const sale = await lateSale(baseURL, process.env.RUSH_PROVIDER_URL);
  // While it is still under way it is drawn as not finished. Others may be on the chart too.
  await expect(section.locator(`.pay-dot.is-open[data-trace="${sale.trace}"]`)).toHaveCount(1, { timeout: 10_000 });
  await sale.settled();
  await expect(section.locator(".ops-standing")).toContainText(/took longer than 2\.0 s\. All are finished now/, { timeout: 10_000 });
  await expect(section.locator(`.pay-dot.is-late[data-trace="${sale.trace}"]`)).toHaveCount(2, { timeout: 10_000 });
  // The chart is measured: this dot stands above the line for late ones, by its real time.
  const named = section.locator(`.pay-dot.is-late[data-trace="${sale.trace}"]`).last();
  await named.scrollIntoViewIfNeeded();
  const [dot, line] = await Promise.all([named.boundingBox(), section.locator(".pay-line.is-limit").boundingBox()]);
  expect(dot!.y + dot!.height / 2).toBeLessThan(line!.y);
  await page.mouse.click(dot!.x + dot!.width / 2, dot!.y + dot!.height / 2);
  const traced = section.locator(".traced");
  await expect(traced).toContainText(sale.trace);
  await expect(traced).toContainText(sale.run);
  await expect(traced.locator(".bars .is-lost")).toHaveCount(2);
  await expect(traced.locator(".bars .is-lost").first()).toContainText("Approve the payment, try 1");
  await expect(traced.locator(".bars .is-lost").first()).toContainText("no answer");
  await traced.getByRole("button", { name: `Open seat ${sale.seat}` }).click();
  const seat = traced.locator(".inspector");
  await expect(seat.getByRole("heading")).toHaveText(sale.seat);
  await expect(seat).toContainText("Sold");
  await expect(seat).toContainText(sale.buyer.replace("buyer-", ""));
  expect(errors).toEqual([]);
});

test("an address with a trace opens it, and a wrong one says so", async ({ page, baseURL }) => {
  const sale = await lateSale(baseURL, process.env.RUSH_PROVIDER_URL, { sales: 1, late: 0 });
  await sale.settled();
  await page.goto(`/#trace=${sale.trace}`);
  await expect(page.locator("#watch .traced")).toContainText(`seat ${sale.seat}`);
  await page.goto("/#trace=req_aaaaaaaaaaaaaaaa");
  await page.reload();
  await expect(page.locator("#watch").getByRole("alert")).toBeVisible();
  await expect(page.locator("#watch .traced")).toHaveCount(0);
});

test("without an answer the view says so and keeps the last time it knew", async ({ page }) => {
  await page.goto("/#watch");
  const section = page.locator("#watch");
  await expect(section.locator(".ops")).toBeVisible({ timeout: 10_000 });
  await page.route("**/local/operations*", async (r) => {
    const v = await (await r.fetch()).json();
    v.payments = null; v.paymentsTotal = 0; v.readAt = new Date(Date.parse(v.at) - 60_000).toISOString();
    for (const s of v.samples) { s.database = null; s.changes = null; }
    await r.fulfill({ json: v });
  });
  await expect(section.locator(".ops-standing")).toContainText("The database does not answer", { timeout: 8000 });
  await expect(section.locator(".ops-standing")).toContainText(/Last known at \d\d:\d\d:\d\d UTC/);
  await expect(section.locator(".pay-over")).toContainText("Unknown");
  await expect(section.locator(".ops dl > div", { hasText: "Needs somebody" }).locator("dd b")).toHaveText("unknown", { timeout: 8000 });
  await page.unroute("**/local/operations*");
  await page.route("**/local/operations*", (r) => r.abort());
  await expect(section.getByRole("alert")).toContainText(/The last answer came at/, { timeout: 8000 });
});
