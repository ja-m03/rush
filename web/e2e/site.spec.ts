import AxeBuilder from "@axe-core/playwright";
import { expect, test } from "@playwright/test";

// The packed page below its path, as a host would deliver it. Whatever is asked beside that path, or of
// the local service, is a mistake of the page. The recordings' own tests are in recording.spec.ts.
const site = (process.env.RUSH_REPLAY_URL ?? "").replace(/\/?$/, "/");
let beside: string[] = [], errors: string[] = [];
test.beforeEach(async ({ context, page }) => {
  beside = []; errors = [];
  await context.route((url) => url.protocol.startsWith("http") && (!`${url.origin}${url.pathname}/`.startsWith(site) || /\/(v1|local|health)\//.test(url.pathname)), (route) => { beside.push(route.request().url()); return route.abort(); });
  page.on("websocket", (w) => beside.push(w.url()));
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("response", (r) => { if (r.status() >= 400) errors.push(`${r.status()} ${r.url()}`); });
});

test("nothing is asked beside the path, whatever is pressed, and every link leads somewhere", async ({ page, request }) => {
  test.setTimeout(90_000);
  await page.goto(site);
  await expect(page.locator(".mode")).toHaveText(/^Recorded run, /);
  for (const section of await page.locator("section[id]").all()) { await section.scrollIntoViewIfNeeded(); await page.waitForTimeout(150); }
  for (const name of ["Skip to outcome", "Run with protection", "Skip to outcome"]) await page.getByRole("button", { name, exact: true }).first().click({ timeout: 5000 });
  await expect(page.locator(".race .story")).toContainText(/One seat\. One order\./);
  // Everything that could start something live says that it needs the service, or plays what is stored.
  await page.locator("#crowd").getByRole("button", { name: /^Play/ }).first().click({ timeout: 5000 });
  await page.waitForTimeout(600);
  await expect(page.getByText("Local live", { exact: true })).toHaveCount(0);
  for (const d of await page.locator("details:not([open]) > summary").all()) if (await d.isVisible()) await d.click();
  const links = await page.locator("a[href]").evaluateAll((all) => [...new Set((all as HTMLAnchorElement[]).map((a) => a.href))]);
  expect(links.length).toBeGreaterThan(10);
  for (const link of links) {
    expect(link.startsWith(site), `${link} leads away`).toBe(true);
    const { hash } = new URL(link);
    expect((await request.get(link)).status(), link).toBe(200);
    if (hash) await expect(page.locator(hash), link).toHaveCount(1);
  }
  expect(beside).toEqual([]);
  expect(errors).toEqual([]);
});

test("without the last slash, with a reload, and with a wrong address it is still the page", async ({ page }) => {
  await page.goto(`${site.slice(0, -1)}?tour=2`);
  expect(page.url().startsWith(site)).toBe(true);
  await expect(page.locator(".tour")).toBeVisible();
  await page.reload();
  await expect(page.locator(".tour")).toBeVisible();
  expect(errors).toEqual([]);
  const answer = await page.goto(`${site}no/such/place/`);
  expect(answer?.status()).toBe(404);
  errors = [];
  expect((await new AxeBuilder({ page }).analyze()).violations.map((v) => v.id)).toEqual([]);
  await page.getByRole("link", { name: "Go to the race" }).click();
  await expect(page.locator(".mode")).toHaveText(/^Recorded run, /);
  expect(beside).toEqual([]);
  expect(errors).toEqual([]);
});
