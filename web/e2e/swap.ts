import type { Page } from "@playwright/test";

/** Gives the page another file instead of a recorded one. The page compares
 *  digests, so they are switched off as in a browser without a secure
 *  connection, and the length stays the same. What is left is what the page
 *  itself understands of a recording. */
export async function swap(page: Page, file: string, change: (body: any) => unknown) {
  await page.addInitScript(() => { Object.defineProperty(crypto, "subtle", { value: undefined, configurable: true }); });
  await page.route(`**/recordings/${file}`, async (route) => {
    const raw = await (await route.fetch()).body(), body = JSON.parse(raw.toString()), text = JSON.stringify(change(body) ?? body);
    const bytes = Buffer.byteLength(text);
    if (bytes > raw.length) throw new Error(`${file} would grow by ${bytes - raw.length} bytes`);
    await route.fulfill({ body: text + " ".repeat(raw.length - bytes), contentType: "application/json" });
  });
}
/** Opens the page and goes to a section. Its recording is loaded when somebody comes near. */
export async function visit(page: Page, id: string, address = "./") {
  await page.goto(address);
  await page.locator(id).scrollIntoViewIfNeeded();
}
/** All changes of a recorded crowd, read without the page's code. */
export async function streamOf(page: Page, name: string) {
  const site = (process.env.RUSH_REPLAY_URL ?? "").replace(/\/?$/, "/"), read = async (f: string) => (await page.request.get(`${site}recordings/${name}/${f}`)).json();
  const [index, trace] = await Promise.all([read("recording.json"), read("trace.json")]);
  const parts = await Promise.all(index.stream.chunks.map((c: any) => read(c.path)));
  const events = parts.flatMap((p) => p.events), seats = parts[0].start.seats.map((s: any) => s.seatId) as string[];
  const offset = Date.parse(trace.recordedAt) - Date.parse(index.stream.startedAt), end = Math.max(trace.elapsedMs, index.stream.elapsedMs - offset);
  return { index, trace, events, seats, offset, end };
}
