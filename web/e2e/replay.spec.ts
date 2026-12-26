import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { swap } from "./swap";

const skip = (page: Page) => page.getByRole("button", { name: "Skip to outcome" }).click();

test("works with the service stopped and asks nobody else for anything", async ({ page, request, baseURL }) => {
  await expect(request.get(`${process.env.RUSH_LIVE_URL}/health/live`, { timeout: 2000 })).rejects.toThrow();
  const asked: string[] = [];
  page.on("request", (r) => asked.push(r.url()));
  await page.goto("/");
  await skip(page);
  await expect(page.getByRole("heading", { name: "Oversold: 2 orders, 1 seat" })).toBeVisible();
  await page.getByRole("button", { name: "Run with protection" }).click();
  await skip(page);
  await expect(page.getByRole("heading", { name: "Passed: 1 order, 1 seat" })).toBeVisible();
  await expect(page.locator(".mode")).toHaveText(/^Recorded run, /);
  await expect(page.getByText("Local live", { exact: true })).toHaveCount(0);
  expect(asked.filter((url) => !url.startsWith(baseURL!) || /\/(v1|local|health)\//.test(url))).toEqual([]);
});

test("shows exactly what the recordings contain", async ({ page, request }) => {
  await page.goto("/");
  for (const [strategy, label] of [["baseline", "Without protection"], ["protected", "With protection"]] as const) {
    const trace = await (await request.get(`/recordings/duel-${strategy}/trace.json`)).json();
    await page.getByRole("region", { name: "The race" }).locator(".switch").getByText(label).click();
    await skip(page);
    const refs = trace.replies.flatMap((r: { ref?: string }) => r.ref ?? []);
    await expect(page.locator(".ticket code")).toHaveText(refs);
    const times = trace.steps.filter((s: { buyerId?: string }) => s.buyerId).map((s: { atUs: number }) => `${(s.atUs / 1000).toFixed(3)} ms`);
    expect((await page.locator(".lane time").allTextContents()).sort()).toEqual(times.sort());
  }
});

test("plays by itself to the end", async ({ page }) => {
  await page.goto("/");
  await page.getByRole("button", { name: "Watch the race" }).click();
  await expect(page.getByRole("button", { name: "Pause" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "One seat. Two buyers." })).toBeVisible();
  await expect(page.getByRole("heading", { name: "One seat. Two confirmations." })).toBeVisible({ timeout: 15_000 });
});

test("the whole journey works from the keyboard", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("button", { name: "Watch the race" })).toBeEnabled();
  const tabTo = async (name: string, key = "Tab", limit = 25) => {
    for (let i = 0; i < limit; i++) {
      await page.keyboard.press(key);
      if (await page.evaluate((n) => (document.activeElement?.getAttribute("aria-label") ?? document.activeElement?.textContent) === n, name)) return;
    }
    throw new Error(`Tab never reached ${name}`);
  };
  await tabTo("Step");
  await page.keyboard.press("ArrowRight");
  await expect(page.getByRole("slider", { name: "Step", exact: true })).toHaveAttribute("aria-valuetext", /Step 1 of 11\. (Mara|Jonah): Looks up C-07/);
  await page.keyboard.press("End");
  await expect(page.getByRole("status").filter({ hasText: "One seat. Two confirmations." })).toHaveCount(1);
  await tabTo("Inspect the evidence", "Shift+Tab", 8); // it is right before the controls, not a walk around the page
  await page.keyboard.press("Enter");
  await expect(page.getByRole("dialog")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Inspect the evidence" })).toBeFocused();
  await page.getByRole("region", { name: "The race" }).getByRole("radio", { name: "Without protection" }).focus();
  await page.keyboard.press("ArrowRight");
  await expect(page.getByRole("heading", { name: "Same seat. Same buyers." })).toBeVisible();
});

// 720 wide is what a 1440 screen offers at 200% zoom.
for (const [width, height] of [[1440, 900], [720, 450], [390, 844], [320, 640]] as const) {
  test(`fits and passes accessibility checks at ${width} by ${height}`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    await page.goto("/");
    const action = page.getByRole("button", { name: "Watch the race" });
    await expect(action).toBeEnabled();
    if (height > 450) {
      for (const part of [action, page.locator(".the-seat")]) {
        const box = (await part.boundingBox())!;
        expect(box.y + box.height, "the seat and the action are visible without scrolling").toBeLessThanOrEqual(height);
      }
    }
    const check = async () => {
      expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
      const { violations } = await new AxeBuilder({ page }).analyze();
      expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`)).toEqual([]);
    };
    await check();
    await skip(page);
    await check();
    if (process.env.RUSH_SHOTS && height > 640) await page.screenshot({ path: `${process.env.RUSH_SHOTS}/unprotected-${width}.png`, animations: "disabled" });
    await page.getByRole("region", { name: "The race" }).locator(".switch").getByText("With protection").click();
    await skip(page);
    if (width === 1440) {
      const box = (await page.getByRole("region", { name: "Playback" }).boundingBox())!;
      expect(box.y + box.height, "the controls stay in view with the longest story").toBeLessThanOrEqual(height);
    }
    if (process.env.RUSH_SHOTS && height > 640) await page.screenshot({ path: `${process.env.RUSH_SHOTS}/protected-${width}.png`, animations: "disabled" });
    await page.getByRole("button", { name: "Inspect the evidence" }).click();
    await check();
  });
}

test("reduced motion goes straight to the outcome", async ({ browser, baseURL }) => {
  const page = await browser.newPage({ reducedMotion: "reduce", baseURL });
  await page.goto("/");
  await page.getByRole("button", { name: "Watch the race" }).click();
  await expect(page.getByRole("heading", { name: "One seat. Two confirmations." })).toBeVisible({ timeout: 1000 });
  await page.close();
});

test("missing and damaged recordings are reported, never guessed", async ({ page }) => {
  await page.route("**/duel-baseline/trace.json", (route) => route.fulfill({ status: 404 }));
  await swap(page, "duel-protected/trace.json", (trace) => { trace.steps.pop(); });
  await page.goto("/");
  await expect(page.locator(".problem")).toContainText("missing");
  await expect(page.getByRole("button", { name: "Watch the race" })).toBeDisabled();

  await page.getByRole("region", { name: "The race" }).locator(".switch").getByText("With protection").click();
  await expect(page.locator(".problem")).toContainText("damaged: the ending is missing");
  await expect(page.getByRole("heading", { name: /Passed|Oversold/ })).toHaveCount(0);
});
