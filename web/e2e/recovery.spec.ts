import AxeBuilder from "@axe-core/playwright";
import { expect, test } from "@playwright/test";

test("every story shows what was recorded, and how the fault was made", async ({ page, request }) => {
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => { if (m.type() === "error") errors.push(m.text()); });
  const recorded = await (await request.get("/recordings/recovery.json")).json();
  await page.goto("/"); await page.locator("#crash").scrollIntoViewIfNeeded(); // it loads when somebody comes to it
  const story = page.locator("#crash .recovered");
  for (const c of recorded.cases) {
    await page.locator("#crash .faults label").filter({ hasText: c.title }).click();
    await expect(story.getByRole("heading", { name: c.title })).toBeVisible();
    await expect(story.locator(".how-made")).toHaveText(({ process_killed: "Real crash", process_frozen: "Frozen on purpose", error_returned: "Error on purpose", connection_cut: "Connection cut on purpose" } as Record<string, string>)[c.how]!);
    await expect(story.locator(".moments li")).toHaveCount(c.timeline.length);
    await expect(story.locator(".moments time")).toHaveText(c.timeline.map((m: { atMs: number }) => `${(m.atMs / 1000).toFixed(m.atMs < 9950 ? 2 : 1)} s`));
    await expect(story.locator(".outcome")).toHaveText(c.outcome);
    await expect(story.locator("tbody tr").nth(1).locator("td").nth(1)).toHaveText(c.orderId);
    await expect(story).toContainText(c.run);
    if (c.killedProcess) await expect(story).toContainText(`Process ${c.killedProcess} was replaced by process ${c.replacementProcess}`);
  }
  expect(errors).toEqual([]);
});

test("can be explored from the keyboard", async ({ page }) => {
  await page.goto("/"); await page.locator("#crash").scrollIntoViewIfNeeded(); // it loads when somebody comes to it
  const options = page.locator("#crash .faults input");
  await options.first().focus();
  const first = await page.locator("#recovered-title").textContent();
  await page.keyboard.press("ArrowDown");
  await expect(options.nth(1)).toBeChecked();
  await expect(page.locator("#recovered-title")).not.toHaveText(first!);
});

for (const width of [1440, 390, 320]) {
  test(`fits and passes accessibility checks at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/"); await page.locator("#crash").scrollIntoViewIfNeeded(); // it loads when somebody comes to it
    const section = page.locator("#crash");
    await expect(section.locator(".moments li").first()).toBeVisible();
    for (const i of [0, 3, 5]) {
      await section.locator(".faults label").nth(i).click();
      expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
      // Before and after are the point of the table, so neither may be out of sight.
      expect(await section.locator(".compare").evaluate((e) => e.scrollWidth - e.clientWidth)).toBeLessThanOrEqual(0);
      const { violations } = await new AxeBuilder({ page }).include("#crash").analyze();
      expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`)).toEqual([]);
    }
    await section.locator(".faults label").first().click();
    if (process.env.RUSH_SHOTS && width > 320) await section.screenshot({ path: `${process.env.RUSH_SHOTS}/recovery-${width}.png`, animations: "disabled" });
  });
}

test("a damaged recording is reported, not shown", async ({ page }) => {
  await page.route("**/recordings/recovery.json", async (route) => {
    const r = await (await route.fetch()).json();
    r.cases[2].after.unfinishedJobs = 1;
    await route.fulfill({ json: r });
  });
  await page.goto("/"); await page.locator("#crash").scrollIntoViewIfNeeded(); // it loads when somebody comes to it
  await expect(page.locator("#crash .problem")).toContainText("does not end with one finished order");
  await expect(page.locator("#crash .recovered")).toHaveCount(0);
});
