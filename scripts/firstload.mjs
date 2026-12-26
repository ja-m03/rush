// How much the page weighs and how soon it can be used, on a phone and on a laptop.
import { createRequire } from "node:module";
import { join } from "node:path";
import { root } from "./lib.mjs";
import { replay } from "./replay.mjs";

/** The phone's numbers are those of Lighthouse's "slow 4G" and its four times slower processor. */
export const conditions = {
  phone: { viewport: { width: 390, height: 844 }, latencyMs: 150, downKbps: 1638, upKbps: 750, slowdown: 4, says: "390 by 844, 1.6 Mbit/s, 150 ms delay, processor slowed down four times" },
  laptop: { viewport: { width: 1440, height: 900 }, latencyMs: 40, downKbps: 10240, upKbps: 10240, slowdown: 1, says: "1440 by 900, 10 Mbit/s, 40 ms delay" },
};
const median = (all) => [...all].sort((a, b) => a - b)[Math.floor(all.length / 2)];
const kindOf = (url, type) => (/\/recordings\//.test(url) ? "recording" : type === "Font" ? "fonts" : type === "Document" ? "page" : type === "Stylesheet" ? "styles" : "programs");

/** One visit with an empty cache. It ends when the first step of the race was really shown after a click. */
async function visit(browser, url, c) {
  const context = await browser.newContext({ viewport: c.viewport }), page = await context.newPage(), cdp = await context.newCDPSession(page);
  const asked = new Map(), bytes = {};
  await cdp.send("Network.enable");
  await cdp.send("Network.emulateNetworkConditions", { offline: false, latency: c.latencyMs, downloadThroughput: (c.downKbps * 1024) / 8, uploadThroughput: (c.upKbps * 1024) / 8 });
  await cdp.send("Emulation.setCPUThrottlingRate", { rate: c.slowdown });
  cdp.on("Network.responseReceived", (e) => asked.set(e.requestId, kindOf(e.response.url, e.type)));
  cdp.on("Network.loadingFinished", (e) => { const k = asked.get(e.requestId); if (k) bytes[k] = (bytes[k] ?? 0) + e.encodedDataLength; });
  // The page itself presses the button as soon as it can be pressed, and notes when the picture has changed.
  await page.addInitScript(() => {
    const w = window; w.useful = undefined;
    const look = () => {
      const b = document.querySelector(".race .tools [aria-label='Next step']");
      if (!b || b.disabled) return requestAnimationFrame(look);
      b.click();
      const seen = () => (document.querySelector(".race .lane time") ? requestAnimationFrame(() => { w.useful = performance.now(); }) : requestAnimationFrame(seen));
      seen();
    };
    addEventListener("DOMContentLoaded", look);
  });
  await page.goto(url, { waitUntil: "commit" });
  await page.waitForFunction(() => window.useful, undefined, { timeout: 60_000 });
  const atUse = Object.values(bytes).reduce((a, b) => a + b, 0);
  await page.waitForLoadState("networkidle");
  const told = await page.evaluate(() => ({ usefulMs: Math.round(window.useful), paintMs: Math.round(performance.getEntriesByName("first-contentful-paint")[0]?.startTime ?? NaN) }));
  await context.close();
  return { ...told, bytesAtUse: atUse, bytes };
}

/** @returns {Promise<Record<string, { says: string, runs: number, paintMs: number[], usefulMs: number[], bytes: Record<string, number>, total: number }>>} */
export async function firstLoad({ site = join(root, "web", "out"), runs = 5 } = {}) {
  const { chromium } = createRequire(join(root, "web", "package.json"))("@playwright/test");
  const server = await replay(0, { site }), browser = await chromium.launch(), found = {};
  try {
    for (const [name, c] of Object.entries(conditions)) {
      const all = [];
      for (let i = 0; i < runs; i++) all.push(await visit(browser, `http://127.0.0.1:${server.address().port}/`, c));
      const bytes = all[0].bytes;
      found[name] = { says: c.says, runs, paintMs: all.map((v) => v.paintMs), usefulMs: all.map((v) => v.usefulMs), medianUsefulMs: median(all.map((v) => v.usefulMs)), medianPaintMs: median(all.map((v) => v.paintMs)), bytes, total: Object.values(bytes).reduce((a, b) => a + b, 0) };
    }
    return { browser: `Chromium ${browser.version()}`, found };
  } finally { await browser.close(); server.close(); }
}
