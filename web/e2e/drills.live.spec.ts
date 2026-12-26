import { expect, test, type Page } from "@playwright/test";

const open = async (page: Page, title?: string) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto("/");
  const section = page.locator("#break");
  await expect(section).toContainText("Nothing has run yet.");
  if (title) await section.getByText(title).click();
  // The service wants a second between two experiments, also after another test.
  await page.waitForTimeout(1100);
  return section;
};

test("all six controls run live to the end, with evidence of this very run", async ({ page, request, baseURL }) => {
  const errors: string[] = [], hosts = new Set<string>();
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("request", (r) => hosts.add(new URL(r.url()).host));
  const section = await open(page), runs = new Set<string>();
  for (let i = 0; i < 6; i++) {
    await section.locator("fieldset label").nth(i).click();
    await section.getByRole("button", { name: "Run it live" }).click();
    await expect(section.locator(".recorded")).toContainText("Live, a moment ago", { timeout: 20_000 });
    await expect(section.locator(".drill-verdict")).toContainText("As promised");
    await section.locator(".drill-raw summary").click();
    const { runId, name, state } = await (await request.get(`${baseURL}/local/drills`)).json();
    expect(state).toBe("done");
    runs.add(runId);
    await expect(section.getByRole("link", { name: "Record and check (JSON)" })).toHaveAttribute("href", `/v1/runs/${runId}/report`);
    const { trace, report } = await (await request.get(`${baseURL}/v1/runs/${runId}/report`)).json();
    expect([trace.name, report.verdict]).toEqual([name, "ONE_WINNER"]);
    await expect(section.locator(".drill-steps li")).toHaveCount(trace.steps.length);
    expect(await (await request.get(`${baseURL}/v1/runs/${runId}`)).json()).toMatchObject({ held: 0, paymentPending: 0, confirmed: 1 });
  }
  expect(runs.size).toBe(6);
  expect([...hosts]).toEqual([new URL(baseURL!).host]);
  expect(errors).toEqual([]);
});

test("clicking like mad starts one experiment", async ({ page }) => {
  const section = await open(page, "Mara presses Pay eight times"), started: number[] = [];
  page.on("response", (r) => { if (r.request().method() === "POST" && r.url().endsWith("/local/drills")) started.push(r.status()); });
  await section.getByRole("button", { name: "Run it live" }).evaluate((b: HTMLButtonElement) => { for (let i = 0; i < 10; i++) b.click(); });
  await expect(section.locator(".drill-verdict")).toContainText("As promised", { timeout: 15_000 });
  expect(started.filter((s) => s === 202)).toHaveLength(1);
  expect(started.filter((s) => s !== 202 && s !== 409)).toEqual([]);
  await expect(section.getByRole("button", { name: "Run it again, live" })).toBeEnabled();
});

test("it survives a reload, can be stopped, says that nothing was proven, and the next one works", async ({ page, request, baseURL }) => {
  const section = await open(page, "The payment worker is killed");
  await section.getByRole("button", { name: "Run it live" }).click();
  await expect(section.locator(".drill-now")).toContainText("The worker is killed.", { timeout: 10_000 });
  await expect(section.locator("fieldset input").first()).toBeDisabled();
  await page.reload();
  await expect(section.locator("#drill-title")).toHaveText("The payment worker is killed"); // picked up again
  await section.getByRole("button", { name: "Stop it" }).click();
  await expect(section.locator(".drill-verdict")).toContainText("Stopped", { timeout: 25_000 });
  await expect(section.locator(".drill-verdict")).toContainText("nothing was proven");
  await expect(section.locator(".checks li")).toHaveCount(0);
  const { runId } = await (await request.get(`${baseURL}/local/drills`)).json();
  expect(await (await request.get(`${baseURL}/v1/runs/${runId}`)).json()).toMatchObject({ held: 0, paymentPending: 0 });
  await section.getByRole("button", { name: "Reset" }).click();
  await expect(section).toContainText("Nothing has run yet.");
  await section.getByText("A spectator drops out").click();
  await section.getByRole("button", { name: "Run it live" }).click();
  await expect(section.locator(".drill-verdict")).toContainText("As promised", { timeout: 15_000 });
});

test("without the harness it says why, and offers the recording instead", async ({ page }) => {
  const missing = { "worker-restart": "The program that may end a worker is not running here." };
  await page.routeWebSocket(/\/local\/drills\/stream/, () => {});
  await page.route("**/local/drills", (r) => r.fulfill({ json: { service: "svc_test", seq: 1, state: "idle", missing } }));
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto("/");
  const section = page.locator("#break");
  await section.getByText("The payment worker is killed").click();
  await expect(section).toContainText("It cannot run live here. The program that may end a worker is not running here.");
  await expect(section.getByRole("button", { name: "Run it live" })).toHaveCount(0);
  await section.getByRole("button", { name: "Play the recording" }).click();
  await expect(section.locator(".recorded")).toContainText("Recorded run");
});

test("says so when the service is gone", async ({ page }) => {
  const section = await open(page);
  await page.route("**/local/session", (route) => route.abort());
  await section.getByRole("button", { name: "Run it live" }).click();
  await expect(section.locator(".problem")).toContainText("did not answer");
  await expect(section.getByRole("button", { name: "Run it live" })).toBeEnabled();
});
