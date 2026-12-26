// Measures how smoothly the house is drawn, from the recorded 1,500 buyers.
// A dropped frame is one that the screen would have shown and did not get.
import { createRequire } from "node:module";
import { join } from "node:path";
import { root } from "./lib.mjs";
import { replay } from "./replay.mjs";

const { chromium } = createRequire(join(root, "web", "package.json"))("@playwright/test");
const cases = [
  { name: "desktop", width: 1440, height: 900, density: 1, slowdown: 1 },
  { name: "desktop, high density", width: 1440, height: 900, density: 2, slowdown: 1 },
  { name: "phone size, processor slowed 4 times", width: 390, height: 844, density: 3, slowdown: 4 },
];

/** Runs in the page: the time between frames while something happens. */
const watch = async (ms) => {
  const at = [];
  let tasks = 0;
  const seen = new PerformanceObserver((l) => { tasks += l.getEntries().length; });
  seen.observe({ entryTypes: ["longtask"] });
  await new Promise((done) => { const end = performance.now() + ms, next = (t) => { at.push(t); performance.now() < end ? requestAnimationFrame(next) : done(); }; requestAnimationFrame(next); });
  seen.disconnect();
  return { gaps: at.slice(1).map((t, i) => t - at[i]), longTasks: tasks };
};
const summary = ({ gaps, longTasks }, frame) => {
  const sorted = gaps.toSorted((a, b) => a - b), q = (p) => +sorted[Math.min(sorted.length - 1, Math.floor(p * sorted.length))].toFixed(1);
  const dropped = gaps.reduce((n, g) => n + Math.max(0, Math.round(g / frame) - 1), 0);
  return { frames: gaps.length, dropped, droppedPercent: +((100 * dropped) / (gaps.length + dropped)).toFixed(1), msBetweenFrames: { p50: q(0.5), p95: q(0.95), p99: q(0.99), max: q(1) }, tasksOver50ms: longTasks };
};

/** One case after another, or they would slow each other down. */
export async function frames() {
  const server = await replay(0), browser = await chromium.launch(), out = [];
  try {
    for (const c of cases) {
      const page = await browser.newPage({ viewport: { width: c.width, height: c.height }, deviceScaleFactor: c.density });
      await page.goto(`http://127.0.0.1:${server.address().port}/`);
      const section = page.locator("#crowd"), play = section.getByRole("button", { name: "Play the sale" });
      await section.scrollIntoViewIfNeeded(); // it is loaded when it is near
      await section.locator(".switch").getByText("Full house").click();
      await section.locator(".inspector-raw").waitFor();
      await section.locator(".house").scrollIntoViewIfNeeded();
      await page.waitForTimeout(300);
      const cdp = await page.context().newCDPSession(page);
      await cdp.send("Emulation.setCPUThrottlingRate", { rate: c.slowdown });
      const idle = await page.evaluate(watch, 1000), frame = idle.gaps.toSorted((a, b) => a - b)[idle.gaps.length >> 1];
      const result = { case: c.name, viewport: `${c.width}x${c.height}`, density: c.density, processorSlowdown: c.slowdown, idleFrameMs: +frame.toFixed(1) };
      for (const [name, speed, ms] of [["realSpeed", "1", 6000], ["fourTimesFaster", "4", 4000]]) {
        await section.getByLabel("Playback speed").selectOption(speed);
        await play.click(); // from the beginning
        const seen = await page.evaluate(watch, ms);
        result[name] = { ...summary(seen, frame), seatsSoldMeanwhile: await section.locator(".room-dot.is-sold").count() };
        await section.getByRole("button", { name: "Pause" }).click();
        await page.getByLabel("Time in the crowd").press("End");
      }
      // Selection and zoom are the only things that move by themselves.
      const moving = page.evaluate(watch, 2500);
      for (let i = 0; i < 3; i++) {
        await section.getByRole("button", { name: "Find C-07" }).click();
        await page.waitForTimeout(350);
        await section.getByRole("button", { name: "Whole room" }).click();
        await page.waitForTimeout(350);
      }
      result.zooming = summary(await moving, frame);
      out.push(result);
      await page.close();
    }
    return { browser: `Chromium ${browser.version()}, without a screen and drawing on the processor`, cases: out };
  } finally { await browser.close(); server.close(); }
}
if (process.argv[1]?.endsWith("frames.mjs")) console.log(JSON.stringify(await frames(), null, 1));
