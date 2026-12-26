import { expect, test } from "@playwright/test";
import { visit } from "./swap";

test.describe.configure({ mode: "serial" });

test("switches from the recorded failure to a live race that the database confirms", async ({ page, request, baseURL }) => {
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => { if (m.type() === "error") errors.push(m.text()); });
  await page.goto("/");

  // The unsafe strategy is never live, even here.
  await expect(page.locator(".mode")).toHaveText(/^Recorded run, /);
  await page.getByRole("button", { name: "Skip to outcome" }).click();
  await expect(page.getByRole("heading", { name: "One seat. Two confirmations." })).toBeVisible();
  await expect(page.locator(".ticket code")).toHaveCount(2);

  const answered = page.waitForResponse((r) => r.url().endsWith("/local/scenarios"));
  await page.getByRole("button", { name: "Run with protection" }).click();
  const { trace, report } = await (await answered).json();
  await expect(page.getByText("Local live", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Skip to outcome" }).click();
  await expect(page.getByRole("heading", { name: "One seat. One order." })).toBeVisible();

  // What the page shows, what the database holds, and what the check concluded.
  const shown = await page.locator(".ticket code").allTextContents();
  const seat = await (await request.get(`${baseURL}/v1/runs/${trace.runId}/seats/C-07`)).json();
  expect(shown).toEqual([seat.orderId]);
  expect(seat).toMatchObject({ state: "CONFIRMED", version: 3 });
  expect(report.verdict).toBe("ONE_WINNER");
  expect(report.payments).toMatchObject({ authorizations: 1, captures: 1, voids: 0 });
  const winner = trace.buyers.find((b: { buyerId: string }) => b.buyerId === seat.holderBuyerId).name;
  await expect(page.getByRole("region", { name: new RegExp(winner) }).locator(".ticket")).toContainText(seat.orderId);

  await page.getByRole("button", { name: "Inspect the evidence" }).click();
  await expect(page.getByRole("dialog")).toContainText(trace.runId);
  const link = await page.getByRole("link", { name: "Recording and check (JSON)" }).getAttribute("href");
  expect((await request.get(`${baseURL}${link}`)).status()).toBe(200);
  expect(errors).toEqual([]);
});

test("each press is a new run", async ({ page }) => {
  await page.goto("/");
  await page.getByRole("region", { name: "The race" }).locator(".switch").getByText("With protection").click();
  const runs = new Set<string>();
  for (let i = 0; i < 3; i++) {
    const answered = page.waitForResponse((r) => r.url().endsWith("/local/scenarios"));
    await page.getByRole("button", { name: /^Race .*live$/ }).dblclick(); // the second click must not start a rival run
    runs.add((await (await answered).json()).trace.runId);
    await expect(page.getByRole("button", { name: "Race again, live" })).toBeEnabled();
  }
  expect(runs.size).toBe(3);
});

test("says so when the service stops answering", async ({ page }) => {
  await page.goto("/");
  await page.getByRole("region", { name: "The race" }).locator(".switch").getByText("With protection").click();
  await page.route("**/local/scenarios", (route) => route.abort());
  await page.getByRole("button", { name: "Race for C-07, live" }).click();
  await expect(page.locator(".problem")).toContainText("did not answer");
  await expect(page.getByText("The verdict appears when the race ends.")).toBeVisible();
});

test("opens the doors for a crowd and shows the line the database kept", async ({ page, request, baseURL }) => {
  await visit(page, "#line");
  const section = page.locator("#line"), answered = page.waitForResponse((r) => r.url().endsWith("/local/scenarios"));
  await section.getByRole("button", { name: "Open the doors" }).click();
  const { trace, report } = await (await answered).json();
  expect(report.checks.find((c: { id: string }) => c.id === "LINE").ok).toBe(true);
  await expect(section).toContainText("Live, a moment ago");
  await section.getByRole("button", { name: "Pause" }).click();
  await page.getByLabel("Time in the waiting room").press("End");
  const room = await (await request.get(`${baseURL}/v1/runs/${trace.runId}/admissions`)).json();
  expect(room).toMatchObject({ waiting: 0, admitted: 0, lastTicket: trace.buyers.length });
  const rows = section.locator(".line-chart li button");
  for (const [i, t] of room.tickets.entries()) {
    await rows.nth(i).click();
    await expect(rows.nth(i)).toContainText(String(t.ticket));
    const sale = trace.sales.find((s: { buyerId: string }) => s.buyerId === t.buyerId);
    if (sale) {
      const seat = await (await request.get(`${baseURL}/v1/runs/${trace.runId}/seats/${sale.seatId}`)).json();
      expect(seat).toMatchObject({ state: "CONFIRMED", orderId: sale.orderId, holderBuyerId: t.buyerId });
      await expect(section.locator(".told")).toContainText(sale.orderId);
    }
  }
  expect((await request.get(`${baseURL}${await section.getByRole("link", { name: "This run (JSON)" }).getAttribute("href")}`)).status()).toBe(200);
});
