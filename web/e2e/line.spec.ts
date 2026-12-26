import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { swap, visit } from "./swap";

const seek = (page: Page, us: number) => page.getByLabel("Time in the waiting room").evaluate((e: HTMLInputElement, ms) => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(e, String(ms));
  e.dispatchEvent(new Event("input", { bubbles: true }));
}, Math.round(us / 25_000) * 25);

test("the chart shows what was recorded for every person", async ({ page, request }) => {
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => { if (m.type() === "error") errors.push(m.text()); });
  const room = await (await request.get("/recordings/waiting-room/trace.json")).json();
  await visit(page, "#line");
  const rows = page.locator(".line-chart li button"), told = page.locator("#line .told");
  await expect(rows).toHaveCount(room.buyers.length);
  for (const [i, t] of room.tickets.entries()) {
    const sale = room.sales.find((s: { buyerId: string }) => s.buyerId === t.buyerId);
    await expect(rows.nth(i)).toContainText(`${t.ticket} ${room.buyers.find((b: { buyerId: string }) => b.buyerId === t.buyerId).name}`);
    await expect(rows.nth(i)).toContainText(sale ? `Got ${sale.seatId}` : { LEFT: "Left", LAPSED: "Ran out of time", SOLD_OUT: "Sold out" }[t.state as "LEFT"]);
    await rows.nth(i).click();
    if (sale) await expect(told).toContainText(sale.orderId);
  }
  // Somebody in the middle of the line, before and after their turn.
  const later = room.tickets.find((t: { ticket: number; calledUs?: number; joinedUs: number }) => t.ticket > 6 && t.calledUs);
  await rows.nth(later.ticket - 1).click();
  await seek(page, later.joinedUs + 60_000);
  await expect(told).toContainText(/ahead of you|You are next/);
  await seek(page, later.calledUs + 60_000);
  await expect(told).toContainText("your turn");
  expect(errors).toEqual([]);
});

test("plays, pauses and moves from the keyboard", async ({ page }) => {
  await visit(page, "#line");
  const time = page.locator(".line-time time"), section = page.locator("#line");
  const end = await time.textContent();
  await section.getByRole("button", { name: "Watch" }).click();
  await expect(time).not.toHaveText(end!);
  await section.getByRole("button", { name: "Pause" }).click();
  const paused = await time.textContent();
  await page.getByLabel("Time in the waiting room").press("ArrowRight");
  await expect(time).not.toHaveText(paused!);
  await page.getByLabel("Time in the waiting room").press("Home");
  await expect(time).toHaveText("0.00 s");
  await page.getByLabel("Time in the waiting room").press("End"); // all the way, not one step short
  await expect(time).toHaveText(end!);
  await expect(page.getByLabel("Time in the waiting room")).toHaveAttribute("aria-valuetext", /\d waiting, \d shopping, \d sold/);
  await page.locator(".line-chart li button").nth(3).focus();
  await page.keyboard.press("Enter");
  const checked = page.locator(".line-chart li button[aria-checked=true]"), row = page.locator(".line-chart li button");
  await expect(row.nth(3)).toHaveAttribute("aria-checked", "true");
  await page.keyboard.press("ArrowDown");
  await expect(row.nth(4)).toBeFocused();
  await expect(row.nth(4)).toHaveAttribute("aria-checked", "true");
  await page.keyboard.press("End");
  await page.keyboard.press("ArrowDown"); // past the last one is the first
  await expect(row.nth(0)).toBeFocused();
  await expect(checked).toHaveCount(1);
  await page.keyboard.press("Tab"); // the list is one stop, not twelve
  await expect(page.locator("#line").getByRole("button", { name: "Watch" })).toBeFocused();
});

for (const width of [1440, 390, 320]) {
  test(`fits and passes accessibility checks at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await visit(page, "#line");
    const section = page.locator("#line"), rows = section.locator(".line-chart li button");
    await expect(rows.first()).toBeVisible();
    for (const [row, us] of [[4, 9e9], [9, 6e5], [4, 1e6], [1, 0]] as const) {
      await rows.nth(row).click();
      await seek(page, us);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
      const crowded = await section.locator(".who, .how-ended, .told > *").evaluateAll((all) => all.filter((e) => e.scrollWidth > e.clientWidth + 1 && e.clientWidth > 0).map((e) => e.textContent));
      expect(crowded).toEqual([]);
      const { violations } = await new AxeBuilder({ page }).include("#line").analyze();
      expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`)).toEqual([]);
    }
    // Whoever is chosen, their side stays in sight.
    await rows.last().click();
    await expect(section.locator(".told")).toBeInViewport({ ratio: 0.9 });
    if (process.env.RUSH_SHOTS && width > 320) {
      await rows.nth(4).click();
      await seek(page, 1e6);
      await section.screenshot({ path: `${process.env.RUSH_SHOTS}/waiting-room-${width}.png`, animations: "disabled" });
    }
  });
}

// The slider moves in steps, a recording can end between two of them.
for (const extra of [0, 1, 9_000, 12_500, 24_999]) {
  test(`the slider reaches the very end, ${extra} us past a step`, async ({ page }) => {
    let end = 0;
    await swap(page, "waiting-room/trace.json", (room) => { end = room.endUs = Math.ceil(room.endUs / 25_000) * 25_000 + extra; });
    await visit(page, "#line");
    const time = page.locator(".line-time time"), slider = page.getByLabel("Time in the waiting room");
    await expect(time).toBeVisible(); // the recording is in, so its end is known
    await expect(time).toHaveText(`${(end / 1e6).toFixed(2)} s`);
    const final = await page.locator(".line-chart").innerText();
    await slider.press("Home");
    await expect(time).toHaveText("0.00 s");
    await slider.press("End");
    await expect(time).toHaveText(`${(end / 1e6).toFixed(2)} s`);
    expect(await page.locator(".line-chart").innerText()).toBe(final);
    await slider.press("ArrowLeft"); // and it is not stuck there
    await slider.press("ArrowLeft"); // the first one can be too short to show
    await expect(time).not.toHaveText(`${(end / 1e6).toFixed(2)} s`);
  });
}

test("with reduced motion it moves one change at a time", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await visit(page, "#line");
  await page.locator("#line").getByRole("button", { name: "Watch" }).click();
  const time = page.locator(".line-time time"), seen = new Set<string>();
  for (let i = 0; i < 12; i++) { seen.add((await time.textContent())!); await page.waitForTimeout(100); }
  expect(seen.size).toBeLessThanOrEqual(4);
  expect(seen.size).toBeGreaterThan(1);
});

test("a recording that breaks the rule is reported, not shown", async ({ page }) => {
  await swap(page, "waiting-room/trace.json", (r) => { r.tickets[8].calledUs = r.tickets[8].joinedUs; });
  await visit(page, "#line");
  await expect(page.locator("#line .problem")).toContainText("damaged");
  await expect(page.locator(".line-chart")).toHaveCount(0);
});
