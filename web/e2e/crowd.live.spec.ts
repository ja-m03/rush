import { expect, test, type Page } from "@playwright/test";
import { visit } from "./swap";

const send = async (page: Page) => {
  await visit(page, "#crowd");
  const section = page.locator("#crowd");
  await expect(section.locator(".origin")).toContainText("Recorded run"); // labelled as such until a live one replaces it
  await section.getByRole("button", { name: "Send 200 buyers" }).click();
  // From here on nothing on the page is from the recording any more.
  await expect(section.getByRole("button", { name: "Stop the run" })).toBeVisible();
  await expect(section.locator(".told")).toHaveCount(0);
  await expect(section.locator(".crowd-counts dd").first()).toHaveText(/^[1-9]\d* of 200$/);
  return section;
};

test("one button sends 200 buyers and shows how each one ended", async ({ page, request, baseURL }) => {
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  const section = await send(page);
  await page.reload(); // the crowd does not depend on the page
  await expect(section.getByRole("button", { name: "Stop the run" })).toBeVisible();
  await expect(section.locator(".told")).toContainText("All 200 accounted for", { timeout: 25_000 });
  await expect(section).toContainText("Live, a moment ago");
  await expect(section.locator(".crowd-cells i")).toHaveCount(200);
  // What the page says is what the database of this very run says.
  const { runId } = await (await request.get(`${baseURL}/local/audience`)).json();
  const run = await (await request.get(`${baseURL}/v1/runs/${runId}`)).json();
  await expect(section.locator(".crowd-ends .is-good b")).toHaveText(String(run.confirmed));
  expect(run).toMatchObject({ held: 0, paymentPending: 0 });
  await expect(section.getByRole("link", { name: "Every buyer (JSON)" })).toHaveAttribute("href", `/v1/runs/${runId}/report`);
  expect(errors).toEqual([]);
});

test("F16: seats survive a lost message, an old one and a broken line in mid-show", async ({ page, request, baseURL }) => {
  const done = { dropped: 0, repeated: 0, cut: 0 }, asked: string[] = [];
  await page.routeWebSocket(/\/v1\/runs\/.*\/stream/, (ws) => {
    const service = ws.connectToServer(), number = asked.push(ws.url());
    let first: string | Buffer | undefined, messages = 0;
    service.onMessage((m) => {
      if (!String(m).includes('"type":"events"')) return ws.send(m);
      messages++;
      first ??= m;
      if (number === 1 && messages === 5) { done.dropped++; return; }
      ws.send(m);
      if (number === 2 && messages === 3) { done.repeated++; ws.send(first); }
      if (number === 2 && messages === 6) { done.cut++; void service.close(); void ws.close({ code: 1012 }); }
    });
  });
  const section = await send(page), link = section.locator(".seats-link");
  await expect(section.locator(".told")).toContainText("All 200 accounted for", { timeout: 25_000 });
  expect(done).toEqual({ dropped: 1, repeated: 1, cut: 1 });
  // The page kept what it had each time, and never started from the beginning.
  const cursors = asked.map((url) => Number(new URL(url).searchParams.get("after")));
  expect(cursors.slice(1).every((c, i) => c > cursors[i]!)).toBe(true);
  await expect(link).toContainText("Live");
  await expect(link).toContainText("1 gap was noticed and filled");
  await expect(link).toContainText(/\d+ changes? came twice and counted once/);
  await expect(link).toContainText(/Compared with the service's own list after change \d+: the same/, { timeout: 15_000 });
  await expect(link).not.toContainText("fresh copy");
  // The seats on the page are the seats that were booked.
  const { runId } = await (await request.get(`${baseURL}/local/audience`)).json();
  const run = await (await request.get(`${baseURL}/v1/runs/${runId}`)).json();
  await expect(section.locator(".room-dot.is-sold")).toHaveCount(run.confirmed);
  await expect(section.locator(".numbers dd b")).toHaveText(["0", String(80 - run.confirmed), "0", "0", String(run.confirmed), "0"]);
});

test("without WebSocket the page says so and still gets there", async ({ page }) => {
  await page.routeWebSocket(/stream/, (ws) => ws.close({ code: 1011 }));
  const section = await send(page);
  await expect(section.locator(".seats-link")).toContainText("Connection lost, trying again");
  await expect(section.locator(".seats-link")).toContainText(/Last news at \d\d:\d\d:\d\d\. The sale goes on without this page\./);
  await expect(section.locator(".told")).toContainText("All 200 accounted for", { timeout: 30_000 });
  await expect.poll(() => section.locator(".room-dot.is-sold").count(), { timeout: 10_000 }).toBeGreaterThan(60);
});

test("nothing asks again and again while a crowd is live", async ({ page }) => {
  const asked: string[] = [];
  page.on("request", (r) => { if (r.resourceType() === "fetch") asked.push(new URL(r.url()).pathname); });
  const section = await send(page);
  await expect(section.locator(".seats-link")).toContainText("Live");
  // In mid-show the count and the seats that look sold are the same number.
  await expect.poll(() => section.locator(".room-dot.is-sold").count()).toBeGreaterThan(10);
  const [said, seen] = await section.evaluate((e) => [Number(e.querySelectorAll(".numbers dd b")[4]!.textContent),
    [...e.querySelectorAll(".room-dot")].filter((i) => getComputedStyle(i).fill === "rgb(96, 224, 191)").length]);
  await expect(section.locator(".numbers")).toContainText("not checked yet"); // nobody has compared the orders so far
  expect(seen).toBe(said);
  await expect(section.locator(".told")).toContainText("All 200 accounted for", { timeout: 25_000 });
  // One look when the page opens. The seats are compared at most every two seconds.
  expect(asked.filter((p) => p === "/local/audience")).toHaveLength(2); // one to look, one to send
  expect(asked.filter((p) => p.endsWith("/snapshot")).length).toBeLessThan(10);
  const shots = process.env.RUSH_SHOTS;
  for (const width of shots ? [1440, 390] : []) {
    await page.setViewportSize({ width, height: 900 });
    await section.locator(".house").screenshot({ path: `${shots}/seats-live-${width}.png`, animations: "disabled" });
  }
});

test("stopping it names what is missing, and the next crowd is not affected", async ({ page }) => {
  const section = await send(page);
  await section.getByRole("button", { name: "Stop the run" }).click();
  const told = section.locator(".told");
  await expect(told).toContainText("Incomplete", { timeout: 15_000 });
  await expect(told).toContainText(/\d+ buyers never arrived and \d+ were cut off\. Still open at that moment: \d+ waiting, \d+ shopping/);
  await expect(section.locator(".crowd-ends .is-open")).toHaveCount(2);
  await section.getByRole("button", { name: "Send 200 more" }).click();
  await expect(told).toContainText("All 200 accounted for", { timeout: 25_000 });
});

test("the inspector follows a seat while it is being sold", async ({ page, request, baseURL }) => {
  const section = await send(page), inspector = section.locator(".inspector"), map = section.locator(".room-map");
  await expect(inspector.locator("h3")).toHaveText("C-07");
  await expect(inspector.locator(".inspector-story")).toContainText("Payment collected", { timeout: 25_000 });
  await expect(inspector.locator(".inspector-state")).toContainText("Sold");
  const { runId } = await (await request.get(`${baseURL}/local/audience`)).json();
  const history = await (await request.get(`${baseURL}/v1/runs/${runId}/seats/C-07/history`)).json();
  const raw = JSON.parse((await inspector.locator(".inspector-raw pre").textContent())!);
  expect(raw.receipts).toEqual(history.receipts);
  expect(JSON.stringify(raw)).not.toContain("backendPid");
  await expect(inspector.locator(".inspector-story b").filter({ hasText: "Sold to" })).toHaveCount(1);
  // A seat outside this sale says so instead of staying silent.
  await map.locator("[data-seat='C-07']").focus();
  await page.keyboard.press("ArrowUp");
  await expect(inspector).toContainText("This seat was not on sale in this run");
  // The next page would pick this crowd up if it were still under way.
  await expect(section.locator(".told")).toContainText("All 200 accounted for", { timeout: 25_000 });
});

test("a page that hardly draws still has every change", async ({ page, request, baseURL }) => {
  await page.addInitScript(() => { window.requestAnimationFrame = (f) => window.setTimeout(() => f(performance.now()), 1000); window.cancelAnimationFrame = (n) => window.clearTimeout(n); });
  const section = await send(page);
  await expect(section.locator(".told")).toContainText("All 200 accounted for", { timeout: 25_000 });
  const { runId } = await (await request.get(`${baseURL}/local/audience`)).json();
  await expect(section.locator(".seats-link")).toContainText(/Compared with the service's own list after change \d+: the same/, { timeout: 15_000 });
  const { cursor, counts } = await (await request.get(`${baseURL}/v1/runs/${runId}/snapshot`)).json();
  await expect(section.locator(".seats-link")).toContainText(`after change ${cursor}: the same`);
  await expect(section.locator(".seats-link")).not.toContainText(/gap|fresh copy/);
  await expect(section.locator(".room-dot.is-sold")).toHaveCount(counts.sold);
});

test("says so when the service is gone", async ({ page }) => {
  await visit(page, "#crowd");
  await page.route("**/local/session", (route) => route.abort());
  await page.locator("#crowd").getByRole("button", { name: "Send 200 buyers" }).click();
  await expect(page.locator("#crowd .problem")).toContainText("did not answer");
  await expect(page.locator("#crowd").getByRole("button", { name: "Send 200 buyers" })).toBeEnabled();
});
