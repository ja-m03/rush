import AxeBuilder from "@axe-core/playwright";
import { expect, test } from "@playwright/test";
import { streamOf, swap, visit } from "./swap";

test("shows what was recorded for every buyer, of both runs", async ({ page, request }) => {
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => { if (m.type() === "error") errors.push(m.text()); });
  await visit(page, "#crowd");
  const section = page.locator("#crowd");
  await expect(section.getByRole("button", { name: /Send|Stop/ })).toHaveCount(0); // nothing behind a static page
  for (const [name, label, title] of [["audience-smoke", "200 buyers", "All 200 accounted for"], ["audience-stopped", "Stopped halfway", "Incomplete"], ["audience-show", "Full house", "All 1,500 accounted for"]] as const) {
    await section.locator(".switch").getByText(label).click();
    const run = await (await request.get(`/recordings/${name}/trace.json`)).json();
    await expect(section.locator(".told")).toContainText(title);
    await expect(section.locator(".origin")).toContainText("Recorded run");
    await expect(section.locator(".crowd-cells i")).toHaveCount(run.totals.planned);
    const counts = (await section.locator(".crowd-ends b").allTextContents()).map(Number).sort((a, b) => a - b);
    expect(counts).toEqual((Object.values(run.totals.outcomes) as number[]).sort((a, b) => a - b));
    if (run.stopped) for (const n of [run.stopped.neverStarted, run.stopped.interrupted, run.stopped.waiting, run.stopped.shopping]) await expect(section.locator(".told")).toContainText(String(n));
  }
  expect(errors).toEqual([]);
});

test("the counts follow the time, by keyboard and by pointer", async ({ page, request }) => {
  const run = await (await request.get("/recordings/audience-smoke/trace.json")).json();
  await visit(page, "#crowd");
  const { end } = await streamOf(page, "audience-smoke");
  const section = page.locator("#crowd"), slider = page.getByLabel("Time in the crowd"), arrived = section.locator(".crowd-counts dd").first();
  await expect(arrived).toHaveText("200 of 200");
  await slider.press("Home");
  await expect(arrived).toHaveText(`${run.timeline[0].arrived} of 200`);
  await expect(slider).toHaveAttribute("aria-valuetext", /^0\.0 s\. \d+ arrived, \d+ waiting, \d+ shopping, \d+ got a seat, \d+ left without\.$/);
  await slider.press("ArrowRight");
  await expect(section.locator(".crowd-clock")).toHaveText("0.1 s");
  const plot = section.locator(".crowd-plot > div"), box = (await plot.boundingBox())!;
  await plot.hover({ position: { x: box.width / 2, y: 20 } });
  const half = run.timeline.findLast((t: { atMs: number }) => t.atMs <= end / 2);
  await expect(arrived).toHaveText(`${half.arrived} of 200`);
  await slider.press("End");
  await expect(arrived).toHaveText("200 of 200");
  await expect(section.locator(".crowd-clock")).toHaveText(`${(end / 1000).toFixed(1)} s`);
});

for (const width of [1440, 390, 320]) {
  test(`fits and passes accessibility checks at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ reducedMotion: "reduce" }); // colors change at once, so they are not measured halfway
    await visit(page, "#crowd");
    const section = page.locator("#crowd");
    for (const label of ["Stopped halfway", "200 buyers"]) {
      await section.locator(".switch").getByText(label).click();
      await expect(section.locator(".told")).toContainText(label === "200 buyers" ? "All 200" : "Incomplete");
      await expect(section.locator(".inspector-raw")).toBeVisible();
      await section.locator(".crowd-speed").evaluate((d: HTMLDetailsElement) => { d.open = true; });
      expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
      const crowded = await section.locator("dt, dd, .told > *, .crowd-ends span, .legend").evaluateAll((all) => all.filter((e) => e.scrollWidth > e.clientWidth + 1 && e.clientWidth > 0).map((e) => e.textContent));
      expect(crowded).toEqual([]);
      const { violations } = await new AxeBuilder({ page }).include("#crowd").analyze();
      expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`)).toEqual([]);
      if (process.env.RUSH_SHOTS && width > 320) {
        await page.getByLabel("Time in the crowd").press("End");
        await page.getByLabel("Time in the crowd").blur();
        await section.screenshot({ path: `${process.env.RUSH_SHOTS}/crowd-${label === "200 buyers" ? "complete" : "stopped"}-${width}.png`, animations: "disabled" });
      }
    }
  });
}

test("the seats are drawn from the recorded events, at the moment of the chart", async ({ page }) => {
  await visit(page, "#crowd");
  const { index, events } = await streamOf(page, "audience-smoke");
  const seats = page.locator("#crowd"), slider = page.getByLabel("Time in the crowd"), sold = seats.locator(".room-dot.is-sold");
  await expect(seats.locator(".room-dot:not(.is-off)")).toHaveCount(80);
  await expect(sold).toHaveCount(index.stream.counts.sold);
  await expect(seats).toContainText(`Drawn from change ${events.length} of ${events.length}`);
  await slider.press("Home");
  await expect(sold).toHaveCount(0);
  for (let i = 0; i < 3; i++) await slider.press("PageUp"); // somewhere in the middle
  const drawn = (await seats.locator(".numbers dd b").allTextContents()).slice(1, 5).map(Number);
  expect(drawn.reduce((a, b) => a + b)).toBe(80);
  expect(drawn[1]! + drawn[2]! + drawn[3]!).toBeGreaterThan(0);
  expect(await sold.count()).toBe(drawn[3]);
  for (const [i, look] of ["available", "held", "paying"].entries()) await expect(seats.locator(`.room-dot.is-${look}`)).toHaveCount(drawn[i]!);
});

test("a recorded stream with a missing event is reported, not shown", async ({ page }) => {
  await swap(page, "audience-smoke/stream/000.json", (part) => { part.events.splice(20, 1); });
  await visit(page, "#crowd");
  await expect(page.locator("#crowd .problem")).toContainText("makes no sense");
  await expect(page.locator(".room-dot:not(.is-off)")).toHaveCount(0);
  await expect(page.locator(".numbers dd b").nth(4)).toHaveText("–"); // no number is made up
});

test("a recording whose numbers disagree is reported, not shown", async ({ page }) => {
  await swap(page, "audience-smoke/trace.json", (run) => { run.actors.pop(); });
  await visit(page, "#crowd");
  await expect(page.locator("#crowd .problem")).toContainText("damaged");
  await expect(page.locator(".crowd-ends")).toHaveCount(0);
});
