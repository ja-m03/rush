import { expect, test } from "@playwright/test";
import { lateSale } from "../../scripts/client.mjs";

// The gate runs this against a real Grafana and Prometheus beside a real sale.
const page_ = process.env.RUSH_LIVE_URL!;

test("a delayed payment is found in Grafana, and its diamond leads to the trace and the seat", async ({ page, context }) => {
  test.setTimeout(90_000);
  const from = Date.now() - 1000, sale = await lateSale(page_, process.env.RUSH_PROVIDER_URL);
  await sale.settled();
  const foreign = new Set<string>(), errors: string[] = [];
  context.on("request", (r) => { const u = new URL(r.url()); if (/^http/.test(u.protocol) && u.hostname !== "127.0.0.1") foreign.add(u.origin); });
  page.on("pageerror", (e) => errors.push(e.message));
  await page.setViewportSize({ width: 1440, height: 1700 });
  // The front page is the dashboard, without signing in.
  await page.goto("/");
  for (const title of ["Traffic", "Errors", "How long payments take", "Needs somebody"]) await expect(page.getByRole("heading", { name: title, exact: true })).toBeVisible({ timeout: 20_000 });
  await expect(page.getByText(/^(No data|Panel plugin not found|Datasource .* not found)/)).toHaveCount(0);

  await expect(page.getByRole("link", { name: "Watch it run, in the page" })).toHaveAttribute("href", /#watch$/);

  // The slowest diamond since the sale began is found by its height, as somebody would who knows nothing else.
  const link = page.locator("a", { hasText: "Where the time went" }); // the tooltip hides itself from assistive technology
  const marks = page.locator('[data-testid="data-testid Exemplar marker"]');
  await expect(async () => {
    await page.goto(`/d/rush?from=${from}&to=now`);
    await expect(marks.first()).toBeVisible({ timeout: 8000 });
    const top = (await Promise.all((await marks.all()).map((m) => m.boundingBox()))).filter((b) => b !== null).sort((a, b) => a.y - b.y)[0]!;
    await page.mouse.move(top.x + top.width / 2, top.y + top.height / 2, { steps: 4 });
    await page.mouse.click(top.x + top.width / 2, top.y + top.height / 2);
    await expect(link).toHaveAttribute("href", `${page_}/#trace=${sale.trace}`, { timeout: 2000 });
  }).toPass({ timeout: 45_000 });
  if (process.env.RUSH_SHOTS) await page.screenshot({ path: `${process.env.RUSH_SHOTS}/grafana.png` });

  const [trace] = await Promise.all([context.waitForEvent("page"), link.click()]);
  await expect(trace.locator("#watch .traced")).toContainText(`seat ${sale.seat}`, { timeout: 15_000 });
  await trace.getByRole("button", { name: `Open seat ${sale.seat}` }).click();
  await expect(trace.locator("#watch")).toContainText("Payment approved. Sold to");
  expect([...foreign], "asked somebody outside").toEqual([]);
  expect(errors).toEqual([]);
});

test("a visitor may look and not change anything", async ({ request }) => {
  expect((await request.get("/api/dashboards/uid/rush")).status()).toBe(200);
  expect((await request.post("/api/dashboards/db", { data: { dashboard: { uid: "rush", title: "changed" }, overwrite: true } })).status()).toBeGreaterThanOrEqual(400);
  expect((await request.get("/api/admin/settings")).status()).toBeGreaterThanOrEqual(400);
});
