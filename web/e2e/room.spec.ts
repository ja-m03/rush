import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { streamOf, swap, visit } from "./swap";

const house = async (page: Page, label = "Full house") => {
  await visit(page, "#crowd");
  const section = page.locator("#crowd");
  await section.locator(".switch").getByText(label).click();
  await expect(section.locator(".inspector-raw")).toBeVisible(); // map and evidence are there
  return { section, map: section.locator(".room-map"), inspector: section.locator(".inspector"), slider: page.getByLabel("Time in the crowd") };
};
const seat = (page: Page, id: string) => page.locator(`.room-map [data-seat="${id}"]`);
/** The seats and counts at a moment, worked out here from the recorded events, without the page's code. */
async function known(page: Page, name: string, ms: number) {
  const { trace, index, seats, offset, end, events } = await streamOf(page, name), stream = { events, counts: index.stream.counts, end };
  const until = offset + ms, state = new Map<string, string>(seats.map((id) => [id, "AVAILABLE"]));
  for (const e of stream.events) if (e.elapsedMs <= until) state.set(e.seatId, e.to);
  const count = (s: string) => [...state.values()].filter((x) => x === s).length;
  const waiting = trace.timeline.findLast((t: any) => t.atMs <= ms)!.waiting;
  return { state, stream, trace, numbers: [waiting, count("AVAILABLE"), count("HELD"), count("PAYMENT_PENDING"), count("CONFIRMED")] };
}
/** Where a seat is on the screen. The browser's own box adds room for the outline, which makes a seat look half as large again. */
const disc = (page: Page, id: string) => seat(page, id).evaluate((e) => {
  const b = (e as SVGGraphicsElement).getBBox(), m = (e as SVGGraphicsElement).getScreenCTM()!, c = new DOMPoint(b.x + b.width / 2, b.y + b.height / 2).matrixTransform(m);
  return { x: c.x, y: c.y, width: b.width * m.a };
});
/** The mouse goes by places on the screen, so the whole map has to be on it. */
const inView = (page: Page) => page.locator(".room-map").evaluate((e) => e.scrollIntoView({ block: "center", behavior: "instant" }));
const setTime = (page: Page, ms: number) => page.getByLabel("Time in the crowd").evaluate((e, v) => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(e, String(v));
  e.dispatchEvent(new Event("input", { bubbles: true }));
}, ms);
const looks: Record<string, string> = { AVAILABLE: "available", HELD: "held", PAYMENT_PENDING: "paying", CONFIRMED: "sold" };

for (const [label, name] of [["Full house", "audience-show"], ["200 buyers", "audience-smoke"], ["Stopped halfway", "audience-stopped"]] as const)
  test(`1,000 seats, each looking the way the events say: ${name}`, async ({ page }) => {
    const errors: string[] = [];
    page.on("pageerror", (e) => errors.push(e.message));
    page.on("console", (m) => { if (m.type() === "error") errors.push(m.text()); });
    const { section, map, slider } = await house(page, label);
    await expect(map.locator("[data-seat]")).toHaveCount(1000);
    const places = await map.locator("[data-seat]").evaluateAll((all) => all.map((e) => e.getAttribute("d")!.split("a")[0]));
    expect(new Set(places).size).toBe(1000);
    const max = Number(await slider.getAttribute("max"));
    for (const ms of [0, max * 0.13, max * 0.4, max * 0.77, Infinity].map((x) => (x === Infinity ? x : Math.round(x / 100) * 100))) {
      if (ms === Infinity) await slider.press("End"); else await setTime(page, ms);
      const { state, numbers } = await known(page, name, ms === Infinity ? Number.MAX_SAFE_INTEGER : ms);
      const end = ms === Infinity ? await known(page, name, (await known(page, name, 0)).stream.end) : undefined;
      const expected = end ? end.state : state;
      await expect(section.locator(".numbers dd b")).toHaveText([...(end ? end.numbers : numbers).map((n) => n.toLocaleString("en")), "0"]);
      const drawn = await map.locator("[data-seat]").evaluateAll((all) => all.map((e) => [e.getAttribute("data-seat")!, /is-(\w+)/.exec(e.getAttribute("class")!)![1]!]));
      expect(drawn.filter(([id, look]) => look !== (expected.has(id!) ? looks[expected.get(id!)!] : "off"))).toEqual([]);
    }
    await expect(section.locator(".room-sale")).not.toContainText("Sold out"); // some seats came back in each of these runs
    expect(errors).toEqual([]);
  });

test("a seat is chosen by pointer, by keyboard and from the list", async ({ page }) => {
  const { section, map, inspector } = await house(page);
  const title = inspector.locator("h3");
  await expect(title).toHaveText("C-07");
  // Pointer: the middle of a few seats, in every corner of the room.
  await inView(page);
  for (const id of ["A-01", "A-40", "M-21", "Y-01", "Y-40"]) {
    const box = (await seat(page, id).boundingBox())!;
    await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
    await expect(title).toHaveText(id);
    await expect(seat(page, id)).toHaveAttribute("aria-selected", "true");
  }
  await expect(map.locator("[aria-selected=true]")).toHaveCount(1);
  const stage = (await section.locator(".room-map .stage-name").boundingBox())!;
  await page.mouse.click(stage.x + stage.width / 2, stage.y + stage.height / 2);
  await expect(title).toHaveText("Y-40"); // no seat there
  // Keyboard: one stop for the whole map.
  await expect(map.locator("[tabindex='0']")).toHaveCount(1);
  await section.getByRole("button", { name: "Find C-07" }).click();
  await expect(map).toHaveAttribute("data-zoom", "4");
  await seat(page, "C-07").focus();
  for (const [key, id] of [["ArrowRight", "C-08"], ["ArrowDown", "D-08"], ["End", "D-40"], ["PageDown", "I-40"], ["Control+Home", "A-01"], ["ArrowLeft", "A-01"], ["Control+End", "Y-40"]] as const) {
    await page.keyboard.press(key);
    await expect(title).toHaveText(id);
    await expect(seat(page, id)).toBeFocused();
    await expect.poll(async () => { // the part shown moves along
      const s = (await seat(page, id).boundingBox())!, m = (await map.boundingBox())!;
      return s.x >= m.x - 1 && s.x + s.width <= m.x + m.width + 1 && s.y >= m.y - 1 && s.y + s.height <= m.y + m.height + 1;
    }).toBe(true);
  }
  await page.keyboard.press("Escape");
  await expect(map).toHaveAttribute("data-zoom", "1");
  await page.keyboard.press("Tab"); // and out again with one key
  expect(await page.evaluate(() => document.activeElement?.closest(".room-map"))).toBeNull();
  // List: by seat, by row, by buyer.
  await section.getByText("Find a seat in a list").click();
  const query = page.getByLabel("Seat, row or buyer");
  await expect(section.locator(".room-table tbody tr")).toHaveCount(25);
  await query.fill("k12");
  await query.press("Enter");
  await expect(title).toHaveText("K-12");
  await query.fill("row e");
  await expect(section.locator(".room-table tbody tr")).toHaveCount(40);
  await section.locator(".room-table").getByRole("button", { name: "E-33" }).click();
  await expect(title).toHaveText("E-33");
  await query.fill("nobody");
  await expect(section.locator(".room-list [role=status]")).toContainText("Nothing on sale here matches");
  await query.fill("");
  await page.getByLabel("Row", { exact: true }).selectOption("B");
  await expect(section.locator(".room-table tbody th").first()).toHaveText("B-01");
  await expect(section.locator(".room-band")).toHaveCount(1);
});

test("C-07 through the whole sale: free, held, paying, sold, and what is stored about it", async ({ page }) => {
  const { inspector, map } = await house(page);
  const { stream, trace } = await known(page, "audience-show", 0);
  const mine = stream.events.filter((e: any) => e.seatId === "C-07"), start = Date.parse(trace.recordedAt);
  await setTime(page, 0);
  await expect(inspector.locator(".inspector-state")).toHaveText("Free");
  await expect(inspector).toContainText("Nobody has had this seat yet");
  await expect(inspector).toContainText(`${mine.length} more changes come after this moment`);
  await page.getByLabel("Time in the crowd").press("End");
  const story = inspector.locator(".inspector-story > li");
  await expect(story).toHaveCount(mine.length + 1); // and the money
  for (const [i, e] of mine.entries()) {
    // A click on a time goes there: this change has happened, the next has not.
    await page.getByLabel("Time in the crowd").press("End");
    await story.nth(i).locator(".inspector-time").click();
    await expect(story.nth(i)).toBeVisible();
    await expect(inspector.locator(".inspector-story details > summary").filter({ hasText: /Version/ })).toHaveCount(mine.filter((x: any) => Date.parse(x.decidedAt) <= Date.parse(e.decidedAt)).length);
    await expect(seat(page, "C-07")).toHaveClass(new RegExp(`is-${looks[e.to]}`));
    await expect(story.nth(i).locator(".inspector-time")).toHaveText(`${((Date.parse(e.decidedAt) - start) / 1000).toFixed(2)} s`);
  }
  await page.getByLabel("Time in the crowd").press("End");
  await expect(inspector.locator(".inspector-state")).toContainText("Sold to");
  const { seats } = await (await page.request.get("/recordings/audience-show/seats/C.json")).json(), e = seats["C-07"];
  for (const d of await inspector.locator(".inspector-story details").all()) await d.locator("summary").click();
  for (const code of [e.receipts[0].orderId, e.holds[0].holdId, e.payments.at(-1).effectId, e.attempts[0].requestId, mine[0].eventId]) await expect(inspector.locator(".inspector-story")).toContainText(code);
  await inspector.getByText("as JSON").click();
  expect(JSON.parse((await inspector.locator("pre").textContent())!)).toMatchObject({ seatId: "C-07", runId: trace.runId, receipts: e.receipts, holds: e.holds });
  // Nothing chosen is a state of its own.
  await inspector.getByRole("button", { name: "Close" }).click();
  await expect(inspector).toContainText("Pick a seat");
  await expect(map.locator("[aria-selected=true]")).toHaveCount(0);
  await inspector.getByRole("button", { name: "Start with C-07" }).click();
  await expect(inspector.locator("h3")).toHaveText("C-07");
});

test("playing follows the clock, however few frames there are", async ({ page }) => {
  // A computer that manages two pictures a second.
  await page.addInitScript(() => { window.requestAnimationFrame = (f) => window.setTimeout(() => f(performance.now()), 500); window.cancelAnimationFrame = (n) => window.clearTimeout(n); });
  const { section } = await house(page, "200 buyers");
  const { stream } = await known(page, "audience-smoke", 0);
  await section.getByLabel("Playback speed").selectOption("4");
  const began = Date.now();
  await section.getByRole("button", { name: "Play the sale" }).click();
  await expect(section.getByRole("button", { name: "Pause" })).toBeVisible();
  await expect(section.getByRole("button", { name: "Play the sale" })).toBeVisible({ timeout: 15_000 });
  const took = Date.now() - began;
  expect(took).toBeGreaterThan(stream.end / 4 - 50);
  expect(took).toBeLessThan(stream.end / 4 + 1500);
  await expect(section.locator(".room-dot.is-sold")).toHaveCount(stream.counts.sold);
  // Pause keeps the moment.
  await section.getByRole("button", { name: "Play the sale" }).click();
  await expect(section.locator(".play-clock")).not.toHaveText("0.0 s");
  await section.getByRole("button", { name: "Pause" }).click();
  const at = await section.locator(".play-clock").textContent();
  await page.waitForTimeout(700);
  await expect(section.locator(".play-clock")).toHaveText(at!);
});

test("a seat with two order numbers is shown as sold twice", async ({ page }) => {
  let seatId = "";
  // A fixture made here, not a recording.
  const { trace } = await streamOf(page, "audience-smoke"), [a, b] = trace.actors.filter((x: any) => x.outcome === "booked");
  await swap(page, "audience-smoke/report.json", (report) => ({ ...report, verdict: "OVERSOLD", conflictingRefs: [a.orderId, b.orderId] }));
  await swap(page, "audience-smoke/trace.json", (run) => { run.actors.find((x: any) => x.buyerId === b.buyerId).seatId = seatId = a.seatId; run.source = "fixture"; });
  await visit(page, "#crowd");
  const section = page.locator("#crowd");
  await expect(section.locator(".numbers .is-bad dd b")).toHaveText("1");
  await expect(section.locator(".room-dot.is-disputed")).toHaveCount(1);
  await expect(seat(page, seatId)).toHaveClass(/is-disputed/);
  await expect(section.locator(".line-bar .legend")).toContainText("Illustrative fixture");
  await expect(section.locator(".told")).toContainText("A seat was sold twice");
});

test("missing or foreign evidence is reported beside the seat, and the map stays", async ({ page }) => {
  await page.route("**/seats/C.json", (route) => route.fulfill({ status: 404, body: "" }));
  await swap(page, "audience-smoke/seats/D.json", (r) => { r.seats["D-05"].receipts = []; r.seats["D-05"].holds = []; });
  await visit(page, "#crowd");
  const section = page.locator("#crowd"), inspector = section.locator(".inspector");
  await expect(inspector.locator("[role=alert]")).toContainText("missing from this copy");
  await expect(section.locator(".room-dot.is-sold").first()).toBeVisible();
  await seat(page, "C-05").click();
  await page.keyboard.press("ArrowDown");
  await expect(inspector.locator("[role=alert]")).toContainText("makes no sense");
});

for (const [width, density] of [[1440, 1], [1440, 2], [390, 3], [320, 2]] as const)
  test(`fits at ${width} with ${density} pixels each, and passes accessibility checks`, async ({ browser, baseURL }) => {
    test.setTimeout(90_000); // axe goes through a thousand seats twice
    const context = await browser.newContext({ baseURL, viewport: { width, height: 900 }, deviceScaleFactor: density, reducedMotion: "reduce" }), page = await context.newPage();
    const { section, map, inspector } = await house(page);
    await setTime(page, 9000);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    const crowded = await section.locator(".numbers :is(dt, dd, b, small), .inspector :is(b, small, summary, button), .room-bar :is(button, p > *)").evaluateAll((all) => all.filter((e) => e.clientWidth > 0 && e.scrollWidth > e.clientWidth + 1).map((e) => e.textContent));
    expect(crowded).toEqual([]);
    for (const open of [false, true]) {
      if (open) for (const s of ["Find a seat in a list", "as JSON"]) await section.getByText(s).click();
      const { violations } = await new AxeBuilder({ page }).include("#crowd").analyze();
      expect(violations.map((v) => `${v.id}: ${v.nodes.slice(0, 3).map((n) => n.target).join(", ")}`)).toEqual([]);
    }
    for (const s of ["Find a seat in a list", "as JSON"]) await section.getByText(s).click();
    const shots = process.env.RUSH_SHOTS;
    if (shots && width !== 320 && density !== 1) await section.locator(".house").screenshot({ path: `${shots}/room-${width}.png`, animations: "disabled" });
    // On a phone a seat is too small to hit, so a tap goes to the nearest one and zooming makes it large.
    await section.getByRole("button", { name: "Find C-07" }).click();
    await inView(page);
    const frame = (await map.boundingBox())!, [first, next, behind] = [await disc(page, "C-07"), await disc(page, "C-08"), await disc(page, "D-08")];
    expect(first.width).toBeGreaterThanOrEqual(24);
    expect(first.x - first.width / 2).toBeGreaterThanOrEqual(frame.x);
    const beside = { x: next.x + (behind.x - next.x) * 0.4, y: next.y + (behind.y - next.y) * 0.4 }; // on no seat, but nearest to C-08
    expect(Math.hypot(beside.x - next.x, beside.y - next.y)).toBeGreaterThan(next.width / 2 + 2);
    await page.mouse.click(beside.x, beside.y);
    await expect(inspector.locator("h3")).toHaveText("C-08");
    if (shots && width !== 320 && density !== 1) await section.locator(".house").screenshot({ path: `${shots}/room-near-${width}.png`, animations: "disabled" });
    // Dragging moves the room and chooses nothing. A picture may have scrolled the page.
    await inView(page);
    const here = (await map.boundingBox())!;
    const before = await inspector.locator("h3").textContent(), was = (await seat(page, "D-12").boundingBox())!.x;
    await page.mouse.move(here.x + here.width * 0.7, here.y + here.height / 2);
    await page.mouse.down();
    await page.mouse.move(here.x + here.width * 0.3, here.y + here.height / 2, { steps: 5 });
    await page.mouse.up();
    expect((await seat(page, "D-12").boundingBox())!.x).toBeLessThan(was - 50);
    await expect(inspector.locator("h3")).toHaveText(before!);
    await context.close();
  });
