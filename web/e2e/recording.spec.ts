import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { streamOf, visit } from "./swap";

// The gate runs this against a page below a subpath, with no service and no other host.
const site = (process.env.RUSH_REPLAY_URL ?? "").replace(/\/?$/, "/");
const get = async (page: Page, path: string) => (await page.request.get(`${site}recordings/${path}`)).json();
let foreign: string[] = [], errors: string[] = [];
test.beforeEach(async ({ context, page }) => {
  foreign = []; errors = [];
  await context.route((url) => !url.href.startsWith(site) && url.protocol !== "data:", (route) => { foreign.push(route.request().url()); return route.abort(); });
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => { if (m.type() === "error" && !/status of 404/.test(m.text())) errors.push(m.text()); });
});
test.afterEach(() => { expect(foreign, "asked somebody else").toEqual([]); expect(errors).toEqual([]); });

const race = (page: Page) => page.locator(".race"), crowd = (page: Page) => page.locator("#crowd");
/** All that the race shows, without the marks for what changed last. */
const picture = (page: Page) => race(page).locator(".story h2, .lanes, .the-seat, .clock b").allInnerTexts();
const address = (page: Page) => new URL(page.url()).searchParams;

for (const name of ["duel-baseline", "duel-protected"])
  test(`every step of ${name} can be linked to and survives a reload`, async ({ page }) => {
    test.setTimeout(90_000);
    const { steps } = await get(page, `${name}/trace.json`);
    await page.goto(`./?run=${name}&step=0`);
    const slider = race(page).getByRole("slider", { name: "Step", exact: true }), seen: string[][] = [];
    await expect(slider).toBeEnabled();
    for (let n = 0; n <= steps.length; n++) {
      if (n) await slider.press("ArrowRight");
      await expect(slider).toHaveAttribute("aria-valuetext", new RegExp(`^Step ${n} of ${steps.length}\\.`));
      seen.push(await picture(page));
      await expect.poll(() => address(page).get("step")).toBe(String(n));
    }
    expect(new Set(seen.map(String)).size).toBeGreaterThan(steps.length / 2);
    for (let n = steps.length; n >= 0; n--) { // each one from nothing
      await page.goto(`./?run=${name}&step=${n}`);
      await expect(slider).toHaveAttribute("aria-valuetext", new RegExp(`^Step ${n} of ${steps.length}\\.`));
      expect(await picture(page), `step ${n}`).toEqual(seen[n]);
      await expect(race(page).getByRole("button", { name: "Play", exact: true })).toBeVisible(); // it stands still
    }
    await page.reload();
    await expect(slider).toHaveAttribute("aria-valuetext", /^Step 0 of/);
  });

test("a link to any moment and seat of a crowd rebuilds it from one part", async ({ page }) => {
  await page.goto("./");
  const large = (await page.request.head(`${site}recordings/audience-show/recording.json`)).ok() ? "audience-show" : "audience-smoke", { events, seats, offset, end, trace, index } = await streamOf(page, large);
  let random = Date.now() % 2147483647;
  test.info().annotations.push({ type: "random seed", description: String(random) });
  const next = (max: number) => (random = (random * 48271) % 2147483647) % max;
  const moments = [0, end, ...Array.from({ length: 6 }, () => next(end)), ...index.stream.chunks.slice(1, 3).map((c: any) => c.fromMs - offset)].filter((ms) => ms >= 0);
  for (const ms of moments) {
    const seat = seats[next(seats.length)]!, asked: string[] = [], listen = (r: { url(): string }) => { if (r.url().includes("/stream/")) asked.push(r.url()); };
    page.on("request", listen);
    await page.goto(`./?run=${large}&ms=${ms}&seat=${seat}`);
    const check = async () => {
      const state = new Map(seats.map((id) => [id, "AVAILABLE"]));
      for (const e of events) if (e.elapsedMs <= offset + ms) state.set(e.seatId, e.to);
      const count = (s: string) => [...state.values()].filter((x) => x === s).length.toLocaleString("en");
      await expect(crowd(page).locator(".numbers dd b")).toHaveText([trace.timeline.findLast((t: any) => t.atMs <= ms).waiting.toLocaleString("en"), ...["AVAILABLE", "HELD", "PAYMENT_PENDING", "CONFIRMED"].map(count), "0"]);
      await expect(crowd(page).locator(".inspector h3")).toHaveText(seat);
      await expect(crowd(page).locator(".room-dot[aria-selected=true]")).toHaveAttribute("data-seat", seat);
      await expect(crowd(page).locator(".play-clock")).toHaveText(`${(ms / 1000).toFixed(1)} s`);
    };
    await check();
    await expect(crowd(page)).toBeInViewport();
    expect(new Set(asked).size, "one part is enough").toBe(1);
    page.off("request", listen);
    if (ms === moments[2]) { await page.reload(); await check(); }
  }
});

// The sections on the way load only when they come near, and move what is below them.
for (const [width, height] of [[1440, 900], [390, 844]] as const)
  for (const wait of [0, 150, 400, 1500])
    test(`a link within the page ends at its section, at ${width} pixels with a recording ${wait} ms late`, async ({ page }) => {
      await page.setViewportSize({ width, height });
      await page.route("**/recordings/operations.json", async (r) => { await new Promise((ok) => setTimeout(ok, wait)); await r.continue(); });
      await page.goto("./");
      await expect(race(page).getByRole("button", { name: "Watch the race" })).toBeEnabled();
      await page.evaluate(() => { location.hash = "how"; });
      await expect(page.locator("#watch .ops")).toBeVisible();
      const there = () => page.evaluate((height) => {
        const top = document.getElementById("how")!.getBoundingClientRect().top, end = scrollY + innerHeight >= document.documentElement.scrollHeight - 2;
        return (end ? top >= 0 && top < height : Math.abs(top) <= 40) ? "there" : `at ${top}, the end of the page: ${end}`;
      }, height);
      // It glides for a second and a half, rests where the section used to be, and then corrects itself.
      await expect.poll(there, { timeout: 6000 }).toBe("there");
      await page.waitForTimeout(1200);
      expect(await there(), "and it stays there").toBe("there");
    });

test("the address follows what is shown, and the link can be copied", async ({ page, context }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.goto("./");
  await expect(race(page).getByRole("button", { name: "Watch the race" })).toBeEnabled();
  expect(new URL(page.url()).search).toBe(""); // nothing touched yet
  await race(page).getByRole("button", { name: "Next step" }).click();
  await expect.poll(() => Object.fromEntries(address(page))).toEqual({ run: "duel-baseline", step: "1" });
  await visit(page, "#crowd");
  await expect(crowd(page).locator(".inspector-raw")).toBeVisible();
  await crowd(page).getByLabel("Time in the crowd").press("Home");
  for (let i = 0; i < 9; i++) await crowd(page).getByLabel("Time in the crowd").press("ArrowRight");
  await crowd(page).locator('[data-seat="C-07"]').press("ArrowRight");
  await expect.poll(() => Object.fromEntries(address(page))).toEqual({ run: "audience-smoke", ms: "900", seat: "C-08" });
  await crowd(page).getByRole("button", { name: "Copy link" }).click();
  await expect(crowd(page).getByRole("button", { name: "Copied" })).toBeVisible();
  const copied = await page.evaluate(() => navigator.clipboard.readText());
  expect(copied).toBe(`${site}?run=audience-smoke&ms=900&seat=C-08`);
  // A link within the page leads there and changes nothing else.
  await page.evaluate(() => { location.hash = "how"; });
  await page.waitForTimeout(300);
  await expect(page.locator("#how")).toBeInViewport();
  await page.goto(copied);
  await expect(crowd(page).locator(".play-clock")).toHaveText("0.9 s");
  await crowd(page).getByRole("button", { name: "Close" }).click(); // no seat is a choice too
  await expect.poll(() => address(page).get("seat")).toBe("none");
  await page.reload();
  await expect(crowd(page).locator(".inspector")).toContainText("Pick a seat");
});

test("drills and the waiting room can be linked to as well", async ({ page }) => {
  await page.goto("./?run=drills/late-approval&step=5");
  await expect(page.locator("#break .drill-steps [aria-current] time")).toBeVisible();
  await expect(page.locator("#break").getByRole("slider")).toHaveAttribute("aria-valuetext", /^Step 5 of/);
  await expect(page.locator("#break")).toBeInViewport();
  await expect(page.locator("#break").getByRole("radio", { name: /approval comes too late/ })).toBeChecked();
  await page.goto("./?run=waiting-room&ms=700");
  await expect(page.locator(".line-time time")).toHaveText("0.70 s");
  await page.reload();
  await expect(page.locator(".line-time time")).toHaveText("0.70 s");
  await expect(page.locator("#line")).toBeInViewport();
});

test("a link opened in a background tab, where nothing is ever in view, still loads what it names", async ({ page }) => {
  await page.addInitScript(() => { window.IntersectionObserver = class { observe() {} disconnect() {} unobserve() {} takeRecords() { return []; } } as never; });
  await page.goto("./?run=audience-smoke&ms=1500&seat=C-07");
  await expect(crowd(page).locator(".play-clock")).toHaveText("1.5 s");
  await expect(crowd(page).locator(".room-dot:not(.is-off)").first()).toBeAttached();
  await page.goto("./?run=waiting-room&ms=700");
  await expect(page.locator(".line-time time")).toHaveText("0.70 s");
});

test("a link that makes no sense shows the usual page and says so", async ({ page }) => {
  const bad = ["run=nonsense", "run=../../secret", "run=%3Cimg%20src%3Dx%20onerror%3Dalert(1)%3E", "run=duel-protected&step=abc", "run=duel-protected&step=-4", "run=audience-smoke&ms=1e9&seat=Z-99", "run=duel-baseline&run=duel-protected", "tour=77", "run=%E0%A4%A", "step=4", "tour=1&run=audience-smoke&ms=9"];
  page.on("dialog", () => { throw new Error("something in the address was run"); });
  for (const q of bad) {
    await page.goto(`./?${q}`);
    const notice = page.locator(".notice");
    await expect(notice, q).toContainText("makes no sense and was left out");
    const box = (await notice.boundingBox())!;
    expect(box.x).toBeGreaterThan(8);
    expect(box.x + box.width).toBeLessThan(page.viewportSize()!.width - 8);
    for (const v of ["nonsense", "secret", "img", "abc", "Z-99", "77"]) await expect(notice).not.toContainText(v);
    await expect(race(page).locator(".primary").or(crowd(page).locator(".room-map")).or(page.locator(".tour .primary")).filter({ visible: true }).first()).toBeVisible();
    await notice.getByRole("button", { name: "Close" }).click();
    await expect(notice).toHaveCount(0);
  }
  await page.goto("./?run=duel-baseline&step=999"); // possible, but not in this recording
  await expect(page.locator(".notice")).toContainText("later step than this recording has");
  await expect(race(page).getByRole("slider", { name: "Step", exact: true })).toHaveAttribute("aria-valuetext", /^Step 11 of 11/);
  await expect.poll(() => address(page).get("step")).toBe("11");
  await page.goto("./?run=audience-smoke&ms=3600000");
  await expect(page.locator(".notice")).toContainText("later moment than this recording has");
  await page.goto("./?run=waiting-room&ms=3600000");
  await expect(page.locator(".notice")).toContainText("later moment than this recording has");
});

test("speeds, pause, single steps and starting again", async ({ page }) => {
  test.setTimeout(90_000);
  const { events, end } = await streamOf(page, "audience-smoke");
  await visit(page, "#crowd");
  const section = crowd(page), clock = section.locator(".play-clock"), play = section.getByRole("button", { name: "Play the sale" }), pause = section.getByRole("button", { name: "Pause" }), speed = section.getByLabel("Playback speed");
  const at = async () => Number((await section.getByLabel("Time in the crowd").getAttribute("aria-valuetext"))!.split(" s")[0]) * 1000;
  await expect(section.locator(".inspector-raw")).toBeVisible();
  for (const [value, factor] of [["0.25", 0.25], ["1", 1], ["4", 4]] as const) {
    await section.getByRole("button", { name: "Back to start" }).click();
    await expect(clock).toHaveText("0.0 s");
    await speed.selectOption(value);
    await expect(section.locator(".origin")).toContainText(factor === 1 ? "in real time" : factor < 1 ? "4 times slower" : "4 times faster");
    const began = Date.now();
    await play.click();
    await page.waitForTimeout(1500);
    await pause.click();
    const real = Date.now() - began, shown = await at();
    expect(shown).toBeGreaterThan(1300 * factor - 150);
    expect(shown).toBeLessThan(real * factor + 150);
    const held = await clock.textContent();
    await page.waitForTimeout(400);
    await expect(clock).toHaveText(held!); // paused is paused
  }
  // From the last change back to the one before, then on to the end, change by change.
  await section.getByRole("button", { name: "Skip to the end" }).click();
  await expect(clock).toHaveText(`${(end / 1000).toFixed(1)} s`);
  const from = section.locator(".seats-from"), n = async () => Number(/change (\d+) of/.exec((await from.textContent())!)![1]);
  expect(await n()).toBe(events.length);
  await expect(section.getByRole("button", { name: "Next change" })).toBeDisabled();
  for (let i = 0; i < 5; i++) { const before = await n(); await section.getByRole("button", { name: "Previous change" }).click(); expect(await n()).toBeLessThan(before); }
  for (let i = 0; i < 5; i++) { const before = await n(); await section.getByRole("button", { name: "Next change" }).click(); expect(await n()).toBeGreaterThan(before); }
  expect(await n()).toBe(events.length);
  // Steps have a speed too. The page itself notes when each one appears.
  const time = async (pace: string) => {
    await race(page).getByLabel("Playback speed").selectOption(pace);
    await race(page).getByRole("button", { name: "Back to start" }).click();
    await race(page).getByRole("slider", { name: "Step", exact: true }).evaluate((e) => {
      const seen: [string, number][] = (window as any).seen = [];
      new MutationObserver(() => seen.push([e.getAttribute("aria-valuetext")!, performance.now()])).observe(e, { attributes: true, attributeFilter: ["aria-valuetext"] });
    });
    await race(page).getByRole("button", { name: "Play", exact: true }).click();
    await expect.poll(() => page.evaluate(() => (window as any).seen.length), { timeout: 20_000 }).toBeGreaterThanOrEqual(5);
    await race(page).getByRole("button", { name: "Pause" }).click();
    const seen: [string, number][] = await page.evaluate(() => (window as any).seen);
    seen.slice(0, 5).forEach(([text], n) => expect(text).toMatch(new RegExp(`^Step ${n + 1} of`))); // and none is left out
    return seen[4]![1] - seen[0]![1];
  };
  await race(page).getByRole("button", { name: "Next step" }).click(); // so that there is a way back
  const slow = await time("0.5"), fast = await time("2");
  expect(slow).toBeGreaterThan(fast * 2);
});

test("with reduced motion nothing plays by itself, and time goes in single pictures", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto("./");
  await page.getByRole("button", { name: /Take the tour/ }).click();
  await expect(race(page).getByRole("slider", { name: "Step", exact: true })).toHaveAttribute("aria-valuetext", /^Step 11 of 11/, { timeout: 1000 });
  await page.getByRole("button", { name: "Run with protection" }).first().click();
  await expect(race(page).locator(".clock b")).not.toHaveText("0.000 ms", { timeout: 1000 });
  await visit(page, "#crowd", "./?run=audience-smoke&ms=0");
  await crowd(page).getByRole("button", { name: "Play the sale" }).click();
  const seen = new Set<string>();
  for (let i = 0; i < 20; i++) { seen.add((await crowd(page).locator(".play-clock").textContent())!); await page.waitForTimeout(75); }
  expect(seen.size).toBeGreaterThan(1);
  expect(seen.size).toBeLessThanOrEqual(5);
});

const visible = (page: Page) => page.evaluate(() => [...document.querySelectorAll("main > .race, main > .how")].filter((e) => e.getClientRects().length).map((e) => e.id || "race"));

test("the tour: four stops with real recordings, one scene at a time, from the keyboard", async ({ page }) => {
  test.setTimeout(60_000);
  const began = Date.now();
  await page.goto("./");
  const start = page.getByRole("button", { name: /Take the tour/ }), tour = page.locator(".tour"), title = tour.locator("h2"), next = tour.locator(".primary");
  await expect(page.getByRole("button", { name: "Watch the race" })).toBeEnabled();
  await expect(tour).toHaveCount(0); // it does not start by itself
  await start.focus();
  await page.keyboard.press("Enter");
  await expect(title).toHaveText("Two buyers want the same seat");
  expect(await visible(page)).toEqual(["race"]);
  await expect(race(page).getByRole("heading", { name: "Oversold: 2 orders, 1 seat" })).toBeVisible({ timeout: 15_000 });
  const unsafe = await get(page, "duel-baseline/trace.json"), safe = await get(page, "duel-protected/trace.json"), lost = await get(page, "drills/lost-reply/trace.json");
  await expect(race(page).locator(".ticket code")).toHaveText(unsafe.replies.map((r: any) => r.ref));

  await next.press("Enter");
  await expect(title).toHaveText("The same two buyers, with protection");
  await expect(title).toBeFocused();
  const decided = safe.steps.filter((s: any) => s.kind === "claim.decided"), loser = decided.find((s: any) => s.outcome === "unavailable"), name = safe.buyers.find((b: any) => b.buyerId === loser.buyerId).name;
  await expect(race(page).getByRole("slider", { name: "Step", exact: true })).toHaveAttribute("aria-valuetext", new RegExp(`^Step ${Math.max(...decided.map((s: any) => s.seq))} of`), { timeout: 15_000 });
  await expect(race(page).getByRole("button", { name: "Play", exact: true })).toBeVisible(); // it stopped there
  await expect(tour).toContainText(`${name} waited`);
  await expect(tour).toContainText("Both files are from the source that was recorded.");
  for (const [link, says] of [["The code", "UPDATE seats SET state = 'HELD'"], ["The test", "func TestF02OneWinnerPerRace("]] as const) {
    const a = tour.getByRole("link", { name: link }), lines = (await (await page.request.get(new URL((await a.getAttribute("href"))!, page.url()).href)).text()).split("\n"), line = Number(/line (\d+)/.exec((await a.textContent())!)![1]);
    expect(lines.slice(line - 1, line + 1).join("\n")).toContain(says);
  }
  await expect.poll(() => Object.fromEntries(address(page))).toMatchObject({ tour: "2", run: "duel-protected", step: String(Math.max(...decided.map((s: any) => s.seq))) });
  await page.reload(); // the same stop, at the same step, standing still
  await expect(title).toHaveText("The same two buyers, with protection");
  await expect(race(page).getByRole("slider", { name: "Step", exact: true })).toHaveAttribute("aria-valuetext", new RegExp(`^Step ${Math.max(...decided.map((s: any) => s.seq))} of`));

  await page.goto("./?tour=2"); // a link that names only the stop leads to the same moment
  await expect(race(page).getByRole("slider", { name: "Step", exact: true })).toHaveAttribute("aria-valuetext", new RegExp(`^Step ${Math.max(...decided.map((s: any) => s.seq))} of`));

  await next.press("Enter");
  await expect(title).toHaveText("An answer gets lost");
  expect(await visible(page)).toEqual(["break"]);
  await expect(tour).toContainText(lost.evidence.seat.receipts[0].orderId);
  await expect(tour).toContainText("2 attempts, one order");
  await expect(page.locator("#break .drill-verdict")).toContainText("As promised", { timeout: 20_000 });
  await page.locator("#break").getByText("The payment worker is killed").click(); // another incident, and the tour waits
  await page.locator("#break").getByRole("button", { name: "Play the recording" }).click();
  await expect(tour).toContainText("one of the other experiments");
  await expect.poll(() => Object.fromEntries(address(page))).toMatchObject({ tour: "3", run: "drills/worker-restart" });

  await next.press("Enter");
  await expect(title).toHaveText("The whole sale");
  expect(await visible(page)).toEqual(["crowd"]);
  const last = address(page).get("run")!, whole = await get(page, `${last}/trace.json`);
  await expect(tour.locator(".tour-facts dd")).toHaveText([whole.totals.planned.toLocaleString("en"), `${whole.totals.outcomes.booked.toLocaleString("en")} of ${whole.capacity.toLocaleString("en")}`, (whole.totals.planned - whole.totals.outcomes.booked).toLocaleString("en"), String(Math.max(...whole.timeline.map((t: any) => t.waiting))), `${(whole.elapsedMs / 1000).toFixed(1)} s`, /^Passed, \d+ rules$/]);
  await tour.getByText("Inspect this run").click();
  await expect(tour.locator("pre")).toContainText(`export check evidence/recordings/${last}`);
  for (const a of await tour.locator(".files a").all()) expect((await page.request.get(new URL((await a.getAttribute("href"))!, page.url()).href)).ok()).toBe(true);
  await page.goBack();
  await expect(title).toHaveText("An answer gets lost");
  await page.goForward();
  await expect(title).toHaveText("The whole sale");
  await next.press("Enter");
  await expect(tour).toHaveCount(0);
  expect((await visible(page)).length).toBeGreaterThan(6);
  test.info().annotations.push({ type: "whole tour", description: `${((Date.now() - began) / 1000).toFixed(1)} s with every recording watched to its end` });
});

test("the tour still works when its largest recording cannot be had", async ({ page }) => {
  await page.route("**/recordings/audience-show/**", (route) => route.fulfill({ status: 404 }));
  await page.goto("./?tour=4");
  await expect(page.locator(".tour-facts dd").first()).toHaveText("200");
  await expect(crowd(page).locator(".room-dot.is-sold").first()).toBeVisible();
  if ((await page.request.head(`${site}recordings/audience-show/recording.json`)).ok()) await expect(page.locator(".notice")).toContainText("This is a smaller recording instead");
  await expect.poll(() => address(page).get("run")).toBe("audience-smoke");
});

test("F20: a cut-off or changed file is reported as incomplete evidence", async ({ page }) => {
  const { index } = await streamOf(page, "audience-smoke");
  const damage = async (file: string, change: (text: string) => string) => {
    await page.unrouteAll();
    await page.route(`**/recordings/audience-smoke/${file}`, async (route) => route.fulfill({ body: change(await (await route.fetch()).text()), contentType: "application/json" }));
    await visit(page, "#crowd");
  };
  const problem = crowd(page).locator(".problem");
  await damage(index.stream.chunks.at(-1).path, (t) => t.slice(0, -500));
  await expect(problem.first()).toContainText(/Incomplete evidence\. stream\/\d+\.json of audience-smoke has [\d,]+ bytes and should have/);
  await expect(crowd(page).locator(".room-dot:not(.is-off)")).toHaveCount(0);
  await damage("trace.json", (t) => t.replace(/ord_\w{16}/, `ord_${"z".repeat(16)}`));
  await expect(problem.first()).toContainText("Incomplete evidence. trace.json of audience-smoke was changed after it was recorded.");
  await expect(crowd(page).locator(".crowd-verdict")).toHaveCount(0); // and no verdict without evidence
  await damage("seats/C.json", (t) => t.replace(/ord_\w{16}/, `ord_${"z".repeat(16)}`));
  await expect(crowd(page).locator(".inspector [role=alert]")).toContainText("seats/C.json of audience-smoke was changed");
  await expect(crowd(page).locator(".room-dot.is-sold").first()).toBeVisible(); // what is whole stays
  await crowd(page).getByText("About this recording").click();
  await crowd(page).getByRole("button", { name: "Check it again" }).click();
  await expect(crowd(page).locator(".origin [role=alert]")).toContainText("Incomplete evidence");
  await expect(crowd(page).locator(".origin-good")).toHaveCount(0);
});

test("any recording can be checked again in the browser, and downloaded", async ({ page }) => {
  await visit(page, "#crowd");
  const origin = crowd(page).locator(".origin"), index = await get(page, "audience-smoke/recording.json");
  await origin.getByText("About this recording").click();
  for (const text of [index.runId, index.revision, index.manifest.sha256.slice(0, 16), index.stream.digest.slice(0, 16)]) await expect(origin).toContainText(text);
  await origin.getByRole("button", { name: "Check it again" }).click();
  await expect(origin.locator(".origin-good")).toBeVisible();
  await expect(origin.locator(".origin-body ul").first().locator("li")).toHaveCount(4);
  await origin.getByText("files to download").click();
  await expect(origin.locator(".origin-files a")).toHaveCount(index.files.length + 1);
});

// 720 by 450 is what a 1440 screen offers at 200% zoom.
for (const [width, height] of [[1440, 900], [720, 450], [390, 844], [320, 640]] as const)
  test(`the tour fits at ${width} by ${height}, covers nothing and passes accessibility checks`, async ({ page }) => {
    test.setTimeout(90_000);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.setViewportSize({ width, height });
    for (const [n, there] of [[1, ".lanes .ticket"], [2, ".tour pre"], [3, "#break .drill-steps"], [4, "#crowd .inspector-raw"]] as const) {
      await page.goto(`./?tour=${n}`);
      if (n === 1) await race(page).getByRole("button", { name: "Skip to outcome" }).click();
      await expect(page.locator(there).first()).toBeVisible();
      if (n === 4) await page.locator(".tour").getByText("Inspect this run").click();
      await (n < 3 ? race(page) : n === 3 ? page.locator("#break") : crowd(page)).getByText("About this recording").click();
      await expect(page.locator(".origin-body").filter({ visible: true })).toBeVisible();
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
      const stuck = await page.locator(".tour, .tour *, .notice").evaluateAll((all) => all.filter((e) => /sticky|fixed|absolute/.test(getComputedStyle(e).position)).map((e) => e.className));
      expect(stuck).toEqual([]);
      const crowded = await page.locator(".tour :is(p, dd, dt, h2, button), .origin :is(dd, dt, p, button, li)").evaluateAll((all) => all.filter((e) => e.clientWidth > 0 && e.scrollWidth > e.clientWidth + 1).map((e) => e.textContent));
      expect(crowded).toEqual([]);
      const { violations } = await new AxeBuilder({ page }).analyze();
      expect(violations.map((v) => `${v.id}: ${v.nodes.slice(0, 3).map((x) => x.target).join(", ")}`), `stop ${n}`).toEqual([]);
      if (process.env.RUSH_SHOTS && height > 640) { await page.goto(`./?tour=${n}`); await expect(page.locator(there).first()).toBeVisible().catch(() => {}); await page.waitForTimeout(300); await page.screenshot({ path: `${process.env.RUSH_SHOTS}/tour-${n}-${width}.png`, animations: "disabled" }); }
    }
  });
