import AxeBuilder from "@axe-core/playwright";
import { expect, type Page, test } from "@playwright/test";

// The review of P17: every size, no pointer, no picture, little data. It runs on the recorded page.
const sections = ["#lab", "#break", "#line", "#crowd", "#crash", "#watch", "#how"];
let errors: string[] = [];
test.beforeEach(({ page }) => { errors = []; page.on("pageerror", (e) => errors.push(e.message)); page.on("console", (m) => { if (m.type() === "error") errors.push(m.text()); }); });
test.afterEach(() => expect(errors).toEqual([]));

const ready = (page: Page) => expect(page.getByRole("button", { name: "Watch the race" })).toBeEnabled();
/** Everything that loads when somebody comes near is there afterwards. */
async function all(page: Page) {
  for (const id of sections) { await page.locator(id).evaluate((e) => e.scrollIntoView({ behavior: "instant", block: "start" })); await page.waitForTimeout(120); }
  await expect(page.locator("#crowd .inspector-raw")).toBeAttached();
  await expect(page.locator("#watch .ops")).toBeVisible();
  await expect(page.locator("#line .line-time")).toBeVisible();
}

// 720 by 450 is a 1440 screen at 200% zoom, 844 by 390 a phone on its side, 1280 by 600 a small laptop with a busy browser.
const sizes = [[320, 640], [390, 844], [768, 1024], [1024, 768], [1440, 900], [1920, 1080], [1280, 600], [720, 450], [844, 390]] as const;
for (const [width, height] of sizes)
  test(`everything fits at ${width} by ${height}`, async ({ page, browserName }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width, height });
    await page.addInitScript(() => {
      const w = window as any; w.moved = 0;
      try { new PerformanceObserver((l) => { for (const e of l.getEntries() as any[]) if (!e.hadRecentInput) w.moved += e.value; }).observe({ type: "layout-shift", buffered: true }); } catch { /* only Chromium measures it */ }
    });
    await page.goto("./"); await ready(page); await page.waitForTimeout(300);
    expect(await page.evaluate(() => (window as any).moved), "nothing moves while it loads").toBeLessThan(0.01);
    for (const part of [page.getByRole("button", { name: "Watch the race" }), page.locator(".the-seat")]) {
      const box = (await part.boundingBox())!;
      expect(box.y + box.height, "the seat and the action are visible without scrolling").toBeLessThanOrEqual(height);
    }
    if (width > 960) expect((await page.locator(".floor .tools").boundingBox())!.y + 44, "and so are the controls").toBeLessThanOrEqual(height);
    await all(page);
    const found = await page.evaluate(() => {
      const visible = [...document.querySelectorAll<HTMLElement>("body *")].filter((e) => e.checkVisibility({ visibilityProperty: true, opacityProperty: true }) && e.getBoundingClientRect().width > 0);
      const name = (e: Element) => `${e.tagName} ${e.className} ${(e.textContent ?? "").trim().slice(0, 40)}`;
      const inText = (e: Element) => e.tagName === "A" && getComputedStyle(e).display === "inline" && [...e.parentElement!.childNodes].some((n) => n.nodeType === 3 && n.textContent!.trim());
      return {
        wide: document.documentElement.scrollWidth - innerWidth,
        small: visible.filter((e) => e.matches("a, button, select, summary, input:not([type=radio])") && !inText(e) && !e.closest("svg, .sr, .skip") && (e.getBoundingClientRect().height < 24 || e.getBoundingClientRect().width < 24)).map(name),
        // The arrow is 12 px wide and at least 6 px from the edge.
        under: visible.filter((e) => e.matches("select") && parseFloat(getComputedStyle(e).paddingRight) < 22).map(name),
        tiny: visible.filter((e) => !e.closest("svg, .sr, .skip") && [...e.childNodes].some((n) => n.nodeType === 3 && n.textContent!.trim()) && parseFloat(getComputedStyle(e).fontSize) < 12).map(name),
      };
    });
    expect(found).toEqual({ wide: 0, small: [], under: [], tiny: [] });
    if (browserName === "chromium") {
      const { violations } = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"]).analyze();
      expect(violations.map((v) => `${v.id}: ${v.nodes.slice(0, 3).map((n) => n.target).join(", ")}`)).toEqual([]);
    }
  });

/** What a person hears who presses a key: the name of what has the focus. */
const at = (page: Page) => page.evaluate(() => { const e = document.activeElement as HTMLElement; return (e.ariaLabel || e.textContent || "").trim(); });
async function tabTo(page: Page, name: string | RegExp, most = 40) {
  for (let i = 0; i < most; i++) { await page.keyboard.press("Tab"); const now = await at(page); if (typeof name === "string" ? now === name : name.test(now)) return; }
  throw new Error(`no way to ${name} with ${most} presses of Tab`);
}

test("the tour tells the same story without a pointer and without any picture", async ({ page }) => {
  await page.addInitScript(() => { addEventListener("pointerdown", () => { throw new Error("a pointer was used"); }, true); });
  await page.goto("./"); await ready(page);
  await page.addStyleTag({ content: "svg, canvas, img { display: none !important; }" });
  await tabTo(page, "Take the tour, about a minute"); await page.keyboard.press("Enter");
  const tour = page.locator(".tour"), race = page.locator(".race"), heading = tour.getByRole("heading");
  await expect(heading).toHaveText("Two buyers want the same seat");
  await tabTo(page, "Skip to outcome"); await page.keyboard.press("Enter");
  await expect(page.locator("main > p[role=status]")).toContainText("One seat. Two confirmations.");
  await expect(race.locator(".lanes")).toContainText("Oversold: 2 orders, 1 seat");
  const orders = await race.locator(".ticket code").allInnerTexts();
  expect(new Set(orders).size, "two different orders for one seat").toBe(2);

  await heading.focus(); await tabTo(page, "Next: run with protection"); await page.keyboard.press("Enter");
  await expect(heading).toHaveText("The same two buyers, with protection"); await expect(heading).toBeFocused();
  await expect(tour).toContainText(/got the row of C-07 first.*waited .* for the same row.*The second write never happened/);
  await tabTo(page, "Skip to outcome"); await page.keyboard.press("Enter");
  await expect(page.locator("main > p[role=status]")).toContainText("One seat. One order.");

  await heading.focus(); await tabTo(page, "Next: lose the reply"); await page.keyboard.press("Enter");
  await expect(heading).toBeFocused();
  await expect(tour).toContainText(/the connection is cut before the answer arrives.*2 attempts, one order ord_\w+ and one collected payment/);
  await tabTo(page, "Next: zoom out to a whole sale"); await page.keyboard.press("Enter");
  await expect(heading).toHaveText("The whole sale"); await expect(heading).toBeFocused();
  await expect(tour).toContainText(/Different buyers[\d,]+Seats sold[\d,]+ of [\d,]+.*Separate checkPassed, \d+ rules/);
  await tabTo(page, "See the whole page"); await page.keyboard.press("Enter");
  await expect(tour).toHaveCount(0);
});

test("the focus can be seen wherever it goes, and nothing holds it", async ({ page, browserName }) => {
  test.setTimeout(90_000);
  for (const [width, height] of [[1440, 900], [720, 450]] as const) {
    await page.setViewportSize({ width, height });
    await page.goto("./"); await ready(page);
    await page.keyboard.press("Tab");
    // Safari leaves links out of the order of Tab unless its owner wants them in it. Everything else is walked there too.
    if (browserName !== "webkit") expect(await at(page), "the first thing Tab reaches").toBe("Skip to the content");
    await all(page);
    await page.evaluate(() => { scrollTo({ top: 0, behavior: "instant" }); document.documentElement.style.scrollBehavior = "auto"; (document.activeElement as HTMLElement).blur(); document.querySelector<HTMLElement>(".skip")!.focus(); });
    const seen: string[] = [], lost: string[] = [];
    // After the last one the browser's own bar is next. Firefox without a window has none and stays where it is.
    const atTheEnd = () => page.evaluate(() => [...document.querySelectorAll<HTMLElement>("a[href],button:not(:disabled),input,select,summary,[tabindex='0'],pre")].filter((e) => e.checkVisibility()).at(-1) === document.activeElement);
    for (let i = 0; i < 260; i++) {
      const now = await page.evaluate(async () => {
        await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))); // WebKit scrolls to it a moment later
        const e = document.activeElement as HTMLElement;
        if (!e || e === document.body) return null;
        const shown = e.matches("input[type=radio]") ? e.nextElementSibling as HTMLElement ?? e : e.closest(".room-map") as HTMLElement ?? e, s = getComputedStyle(shown), r = shown.getBoundingClientRect();
        const x = Math.min(Math.max((r.left + r.right) / 2, 1), innerWidth - 1), y = Math.min(Math.max((Math.max(r.top, 0) + Math.min(r.bottom, innerHeight)) / 2, 1), innerHeight - 1), top = document.elementFromPoint(x, y);
        return { name: `${e.tagName} ${(e.ariaLabel || e.textContent || (e as HTMLInputElement).value || "").trim().slice(0, 40)}`, ring: s.outlineStyle !== "none" && parseFloat(s.outlineWidth) >= 2, inside: r.bottom > 0 && r.top < innerHeight, free: !!top && (shown.contains(top) || top.contains(shown)) };
      });
      if (!now) break;
      seen.push(now.name);
      if (!now.ring || !now.inside || !now.free) lost.push(JSON.stringify(now));
      if (await atTheEnd()) break;
      await page.keyboard.press("Tab");
    }
    expect(lost).toEqual([]);
    expect(seen.length, "it gets to the end of the page").toBeGreaterThan(50);
    expect(seen.length, "and out of it again").toBeLessThan(260);
    expect(seen.at(-1)).toContain("PRE");
  }
});

test("on a phone every section is two touches away, and Escape puts the list away", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 640 });
  await page.goto("./"); await ready(page);
  const button = page.getByRole("button", { name: "Sections" });
  await expect(page.getByRole("navigation").getByRole("link")).toHaveCount(0);
  await button.click();
  await expect(page.getByRole("navigation").getByRole("link")).toHaveCount(7);
  await page.keyboard.press("Escape");
  await expect(button).toBeFocused(); await expect(button).toHaveAttribute("aria-expanded", "false");
  await button.click();
  await page.getByRole("link", { name: "When it crashes" }).click();
  await expect(page.locator("#crash h2").first()).toBeInViewport();
  await expect(button).toHaveAttribute("aria-expanded", "false");
});

test("no button is dead", async ({ page, browserName }) => {
  test.skip(browserName !== "chromium", "the same code everywhere");
  test.setTimeout(120_000);
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.goto("./"); await ready(page); await all(page);
  await page.evaluate(() => { for (const d of document.querySelectorAll("details")) d.open = true; });
  await page.waitForTimeout(500);
  const dead: string[] = [], tried = new Set<string>();
  for (let round = 0; round < 3; round++) { // what one button opens has buttons of its own
    // The list has a button for each of a thousand seats and the experiments rest for a moment. One of a kind is enough.
    const names = await page.evaluate((known) => {
      const of = (e: HTMLButtonElement) => `${e.closest("section[id], .race")?.id || "race"}: ${(e.ariaLabel || e.textContent || "").trim()}`;
      const free = [...document.querySelectorAll("button")].filter((e) => !e.disabled && !e.closest(".room-table") && e.checkVisibility({ visibilityProperty: true }));
      return [...new Set(free.map(of))].filter((n) => !known.includes(n));
    }, [...tried]);
    for (const name of names) {
      // Something that still plays would change the page by itself, and a dead button would look alive.
      await expect.poll(async () => page.evaluate(async () => {
        for (const e of document.querySelectorAll("button")) if (/^Pause\b/.test((e.ariaLabel || e.textContent || "").trim()) && !e.disabled) e.click();
        await new Promise((ok) => setTimeout(ok, 60));
        let changes = 0; const eye = new MutationObserver((l) => { changes += l.length; });
        eye.observe(document.body, { subtree: true, childList: true, attributes: true, characterData: true });
        await new Promise((ok) => setTimeout(ok, 120)); eye.disconnect(); return changes;
      }), { message: `quiet before ${name}`, intervals: [50], timeout: 15_000 }).toBe(0);
      const did = await page.evaluate(async (wanted) => {
        const of = (e: HTMLButtonElement) => `${e.closest("section[id], .race")?.id || "race"}: ${(e.ariaLabel || e.textContent || "").trim()}`;
        const e = [...document.querySelectorAll("button")].find((x) => !x.disabled && x.checkVisibility() && of(x) === wanted);
        if (!e) return undefined; // another button took it away meanwhile
        let changes = 0; const was = location.href + scrollY, eye = new MutationObserver((l) => { changes += l.length; });
        eye.observe(document.body, { subtree: true, childList: true, attributes: true, characterData: true });
        e.click(); await new Promise((ok) => setTimeout(ok, 200)); eye.disconnect();
        return changes > 0 || location.href + scrollY !== was;
      }, name);
      if (did === undefined) continue;
      tried.add(name);
      if (!did) dead.push(name);
      if (await page.getByRole("dialog").count()) await page.keyboard.press("Escape");
      const end = page.locator(".tour").getByRole("button", { name: "End the tour" });
      if (await end.count()) await end.click();
    }
  }
  test.info().annotations.push({ type: "buttons tried", description: String(tried.size) });
  expect(tried.size).toBeGreaterThan(35);
  expect(dead).toEqual([]);
});

test("somebody who saves data loads a section only when they see it", async ({ page, browserName }) => {
  test.skip(browserName !== "chromium", "only Chromium tells a page");
  const asked: string[] = [];
  page.on("request", (r) => { if (r.url().includes("/recordings/")) asked.push(new URL(r.url()).pathname.split("/recordings/")[1]!); });
  await page.addInitScript(() => Object.defineProperty(navigator, "connection", { value: { saveData: true } }));
  await page.goto("./"); await ready(page); await page.waitForTimeout(500);
  expect(asked.filter((a) => !a.startsWith("duel-baseline/"))).toEqual([]);
  await page.locator("#watch").evaluate((e) => e.scrollIntoView({ behavior: "instant" }));
  await expect(page.locator("#watch .ops")).toBeVisible();
  expect(asked).toContain("operations.json");
});

test("a high-contrast theme keeps the marks that carry a meaning", async ({ browser, baseURL, browserName }) => {
  test.skip(browserName !== "chromium", "only Chromium can be told to use one");
  const page = await browser.newPage({ forcedColors: "active", baseURL });
  await page.goto("./"); await ready(page); await all(page);
  const marks = await page.locator(".numbers .seat-cell").evaluateAll((l) => l.map((e) => { const s = getComputedStyle(e); return s.backgroundColor + s.backgroundImage + s.borderColor; }));
  expect(new Set(marks).size, "each state looks different").toBe(marks.length);
  expect(marks.length).toBe(5);
  await page.close();
});
