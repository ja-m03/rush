import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { join } from "node:path";
import { swap } from "./swap";

const open = async (page: Page) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto("/#watch");
  const section = page.locator("#watch");
  await expect(section.locator(".ops")).toBeVisible();
  return section;
};

test("the recorded view says that it is one, asks no service, and shows what is in the file", async ({ page, request }) => {
  const errors: string[] = [], asked: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => { if (m.type() === "error") errors.push(m.text()); });
  page.on("request", (r) => asked.push(new URL(r.url()).pathname));
  const section = await open(page), { view, revision } = await (await request.get("/recordings/operations.json")).json();
  await expect(section).toContainText(/Recorded \d+ \w+ \d{4} at/);
  await expect(section).toContainText(revision);
  await expect(section.locator(".pay-plot .pay-dot")).toHaveCount(view.payments.length);
  // Every late dot can be reached without a pointer.
  const late = view.payments.filter((p: { tookMs: number }) => p.tookMs > view.lateMs).length, more = section.getByRole("button", { name: `Show all ${late}` });
  await expect(section.locator(".pay-late tbody tr")).toHaveCount(Math.min(6, late));
  if (late > 6) { await more.click(); await expect(section.locator(".pay-late tbody tr")).toHaveCount(late); }
  await expect(section.locator(".ops dl > div")).toHaveCount(8);
  expect(asked.filter((p) => /^\/(local|v1|metrics)/.test(p))).toEqual([]);
  expect(errors).toEqual([]);
});

test("from the list to the trace to the seat with the keyboard alone", async ({ page }) => {
  const section = await open(page), first = section.getByRole("button", { name: /^Show trace of/ }).first();
  const seat = await section.locator(".pay-late tbody tr").first().locator("td").first().innerText();
  await first.focus();
  await page.keyboard.press("Enter");
  await expect(section.locator("#traced-title")).toBeFocused();
  await expect(section.locator("#traced-title")).toContainText(seat);
  await page.keyboard.press("Tab"); // close
  await page.keyboard.press("Tab");
  await expect(section.getByRole("button", { name: `Open seat ${seat}` })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(section.locator(".inspector h3")).toHaveText(seat);
  const moment = section.getByRole("slider", { name: "Moment" });
  await moment.focus();
  await page.keyboard.press("Home");
  await expect(section.getByRole("button", { name: "Newest" })).toBeEnabled();
  await section.getByRole("button", { name: "Newest" }).click();
  await expect(section.locator(".ops-when")).toContainText("newest");
});

test("a recording that is not a measured one is not shown", async ({ page }) => {
  await swap(page, "operations.json", (r) => { r.source = "fixture"; });
  await page.goto("/#watch");
  await expect(page.locator("#watch").getByRole("alert")).toContainText("not a measured one");
  await expect(page.locator("#watch .ops")).toHaveCount(0);
});

for (const [width, height] of [[1440, 900], [390, 844], [320, 640]] as const)
  test(`fits ${width} pixels and has no accessibility faults`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    const section = await open(page);
    await section.getByRole("button", { name: /^Show trace of/ }).first().click();
    await section.getByRole("button", { name: /^Open seat/ }).click();
    await expect(section.locator(".inspector-story")).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    const { violations } = await new AxeBuilder({ page }).include("#watch").analyze();
    expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`)).toEqual([]);
    if (process.env.RUSH_SHOTS) await section.screenshot({ path: join(process.env.RUSH_SHOTS, `operations-${width}.png`) });
  });
