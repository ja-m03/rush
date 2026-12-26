import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { swap } from "./swap";

const names = ["rivals", "double-click", "late-approval", "lost-reply", "worker-restart", "spectator"];
const press = (page: Page, who: "Mara" | "Jonah") => page.locator(`#lab section[aria-label=${who}] button`).click();
const watchErrors = (page: Page) => {
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => { if (m.type() === "error") errors.push(m.text()); });
  return errors;
};

test("each control plays its own named recording and asks no service", async ({ page, request }) => {
  await page.emulateMedia({ reducedMotion: "reduce" }); // straight to the outcome
  const errors = watchErrors(page), asked: string[] = [];
  page.on("request", (r) => asked.push(`${r.method()} ${new URL(r.url()).host}${new URL(r.url()).pathname}`));
  await page.goto("/");
  const section = page.locator("#break");
  await expect(section).toContainText("plays a named recording of a real run");
  await expect(section).toContainText("Nothing has been played yet.");
  await expect(section.locator(".faults label, fieldset label")).toHaveCount(6);
  for (const [i, name] of names.entries()) {
    const { ...d } = await (await request.get(`/recordings/drills/${name}/trace.json`)).json();
    await section.locator("fieldset label").nth(i).click();
    await expect(section.locator(".drill-end, .drill-steps, .programs")).toHaveCount(0); // nothing of the one before
    await expect(section.locator(".recovered > dl dd")).toHaveCount(2);
    await section.getByRole("button", { name: "Play the recording" }).click();
    await expect(section.locator(".recorded")).toContainText(`drills/${name}`);
    await expect(section.locator(".recorded")).toContainText("Recorded run");
    await expect(section.locator(".drill-steps li")).toHaveCount(d.steps.length);
    await expect(section.locator(".drill-verdict")).toContainText("As promised");
    await expect(section.locator(".checks li.is-ok")).toHaveCount(d.promises.length);
    await expect(section.locator(".drill-seat")).toContainText("C-07: Sold");
    // The map lights exactly the programs that left a trace in this run.
    const map = section.locator(".drill-programs");
    if (i === 0) { await expect(map).not.toHaveAttribute("open"); await map.locator("summary").click(); }
    const lit = await map.locator("li.is-lit").evaluateAll((all) => all.map((e) => (e as HTMLElement).dataset.part));
    expect(lit.sort(), name).toEqual(d.parts.filter((p: { count: number }) => p.count > 0).map((p: { id: string }) => p.id).sort());
    await expect(map.locator("li:not(.is-lit)").first()).toContainText("Not involved");
    await section.locator(".drill-raw summary").click();
    await expect(section.locator(".drill-raw tbody tr")).toHaveCount(d.evidence.requests.length);
    await expect(section.getByRole("link", { name: "Record (JSON)" })).toHaveAttribute("href", `/recordings/drills/${name}/trace.json`);
    await section.getByRole("button", { name: "Reset" }).click();
    await expect(section).toContainText("Nothing has been played yet.");
  }
  const host = new URL(page.url()).host;
  expect(asked.filter((a) => !a.startsWith(`GET ${host}/`) || a.includes("/local/") || a.includes("/v1/"))).toEqual([]);
  expect(errors).toEqual([]);
});

test("a recording can be stepped through, and explains the seat at each step", async ({ page }) => {
  await page.goto("/");
  const section = page.locator("#break"), tools = section.getByRole("region", { name: "Steps of the experiment" }), seat = section.locator(".drill-seat");
  await section.getByText("The approval comes too late").click();
  await section.getByRole("button", { name: "Play the recording" }).click();
  await tools.getByRole("button", { name: "Pause" }).click();
  await tools.getByRole("button", { name: "Skip to outcome" }).click();
  await tools.getByRole("button", { name: "Back to start" }).click();
  await expect(section.locator(".ticket-space")).toHaveText("The result appears at the last step.");
  await expect(seat).toContainText("C-07: Free");
  const slider = tools.getByRole("slider"), heard: string[] = [];
  await expect(slider).toBeInViewport();
  expect(Number(await slider.evaluate((e) => getComputedStyle(e).opacity))).toBe(1);
  await slider.focus();
  for (let n = Number(await slider.getAttribute("max")); n > 0; n--) {
    await page.keyboard.press("ArrowRight");
    const now = (await seat.locator("b").textContent())!;
    if (heard.at(-1) !== now) heard.push(now);
    await expect(section.locator(".drill-steps [aria-current]")).toHaveCount(1);
  }
  expect(heard).toEqual(["C-07: Free", "C-07: Held", "C-07: Paying", "C-07: Free", "C-07: Held", "C-07: Paying", "C-07: Sold"]);
  await expect(section.locator(".drill-verdict")).toContainText("As promised");
  await tools.getByRole("button", { name: "Previous step" }).click();
  await expect(section.locator(".drill-verdict")).toHaveCount(0);
});

test("a recording that broke its promise or lost its check is never shown as a success", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  const change = async (path: string, edit: (d: any) => void) => {
    await page.unrouteAll();
    await swap(page, `drills/lost-reply/${path}.json`, edit);
    await page.goto("/");
    await page.getByText("The answer never arrives").click();
    await page.locator("#break").getByRole("button", { name: "Play the recording" }).click();
  };
  const verdict = page.locator(".drill-verdict");
  await change("trace", (d) => { d.promises[1].ok = false; });
  await expect(verdict).toContainText("Not as promised");
  await change("report", (d) => { d.verdict = "INCOMPLETE"; });
  await expect(verdict).toContainText("Not confirmed");
  await change("trace", (d) => { d.steps.pop(); d.runId = "run_2222222222222222"; });
  await expect(page.locator("#break .problem")).toContainText("damaged");
  await expect(verdict).toHaveCount(0);
});

test("the lab: one order of events fails without protection, another does not, and it can be taken back", async ({ page }) => {
  const asked: string[] = [];
  await page.goto("/");
  await page.waitForLoadState("networkidle");
  page.on("request", (r) => { if (!r.url().includes("/recordings/")) asked.push(r.url()); }); // sections further down read theirs when they come near
  const lab = page.locator("#lab"), said = lab.locator(".lab-said"), orders = lab.locator(".lab-seat .is-bad dd");
  await expect(lab.locator(".how-made")).toHaveText("Browser model");
  for (const who of ["Mara", "Jonah", "Mara", "Jonah"] as const) await press(page, who);
  await expect(said).toContainText("one seat and two orders");
  await expect(orders).toContainText("2 Mara and Jonah");
  await lab.getByRole("button", { name: "Take a step back" }).click();
  await lab.getByRole("button", { name: "Take a step back" }).click();
  await expect(said).toContainText("Now both of them believe they can have it.");
  await expect(orders).toHaveCount(0);
  await lab.getByRole("button", { name: "Step forward again" }).click();
  await expect(said).toContainText("Mara books C-07.");
  await lab.getByRole("button", { name: "Start again" }).click();
  for (const who of ["Mara", "Mara", "Jonah"] as const) await press(page, who); // first one, then the other
  await expect(said).toContainText("one seat and one order");
  await expect(lab.locator("section[aria-label=Jonah]")).toContainText("Was refused");
  expect(asked).toEqual([]);
});

test("the lab: with protection every one of the listed orders of events ends with one order", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto("/");
  const lab = page.locator("#lab"), rows = lab.locator(".lab-all li button"), said = lab.locator(".lab-said");
  await expect(rows).toHaveCount(6);
  let twice = 0;
  for (const row of await rows.all()) { await row.click(); if (/two orders/.test((await said.textContent())!)) twice++; }
  expect(twice).toBe(4);
  await lab.getByText("With protection").click();
  await lab.locator(".lab-all summary").click();
  await expect(rows).toHaveCount(14);
  for (const row of await rows.all()) { await row.click(); await expect(said).toContainText("one seat and one order"); }
  await lab.getByRole("button", { name: "Start again" }).click();
  for (const who of ["Mara", "Jonah", "Mara", "Jonah"] as const) await press(page, who);
  await expect(said).toContainText("The database makes Jonah wait.");
  await expect(lab.locator("section[aria-label=Jonah] button")).toBeDisabled();
  await press(page, "Mara");
  await press(page, "Jonah");
  await expect(said).toContainText("Jonah is refused, and no second order is written.");
});

test("the lab points to the real test and the recorded race", async ({ page, request }) => {
  await page.goto("/");
  const proof = page.locator(".lab-proof");
  for (const [mode, test, race] of [["Without protection", "TestF01ForcedRaceIssuesTwoReceipts", "OVERSOLD"], ["With protection", "TestF02OneWinnerPerRace", "ONE_WINNER"]] as const) {
    await page.locator("#lab").getByText(mode).click();
    const source = await (await request.get((await proof.getByRole("link", { name: test }).getAttribute("href"))!)).text();
    const line = Number((await proof.locator("code").textContent())!.split(":").at(-1));
    expect(source.split("\n")[line - 1]).toContain(`func ${test}(`);
    const trace = (await proof.getByRole("link", { name: "a recorded race" }).getAttribute("href"))!;
    expect((await (await request.get(trace.replace("trace", "report"))).json()).verdict).toBe(race);
  }
});

for (const width of [1440, 768, 390, 320]) {
  test(`fits and passes accessibility checks at ${width}`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/");
    const lab = page.locator("#lab"), section = page.locator("#break"), shots = process.env.RUSH_SHOTS;
    const sound = async (id: string) => {
      expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
      const { violations } = await new AxeBuilder({ page }).include(id).analyze();
      expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`)).toEqual([]);
    };
    for (const who of ["Mara", "Jonah", "Mara", "Jonah"] as const) await press(page, who);
    await sound("#lab");
    if (shots && (width === 1440 || width === 390)) await lab.screenshot({ path: `${shots}/lab-${width}.png`, animations: "disabled" });
    await lab.getByText("With protection").click();
    await lab.locator(".lab-all summary").click();
    await sound("#lab");
    await sound("#break");
    await section.getByText("The payment worker is killed").click();
    await section.getByRole("button", { name: "Play the recording" }).click();
    await section.getByText("Which programs took part").click();
    await section.locator(".drill-raw summary").click();
    await expect(section.locator(".drill-verdict")).toContainText("As promised");
    await sound("#break");
    // No text may stick out of a box of the map.
    expect(await section.locator(".programs li").evaluateAll((all) => all.filter((e) => e.scrollWidth > e.clientWidth || e.scrollHeight > e.clientHeight).length)).toBe(0);
    await section.locator(".drill-raw summary").click();
    if (shots && (width === 1440 || width === 390)) await section.screenshot({ path: `${shots}/drills-${width}.png`, animations: "disabled" });
  });
}
