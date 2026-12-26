import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { conditions, firstLoad } from "../firstload.mjs";
import { expect, gate, root, run } from "../lib.mjs";
import { buildWeb, designPage, designSabotage } from "../web.mjs";

const LIMIT = 1_000_000; // what the brief suggests for the first load, compressed
const png = (file) => { const b = readFileSync(file); expect(b.length > 5000 && b.toString("latin1", 1, 4) === "PNG", `${file} is no picture`); return `${b.readUInt32BE(16)} by ${b.readUInt32BE(20)}`; };

export default () => gate("P17 the page reviewed at every size, without a pointer and without pictures", join(root, "evidence", "gates", "p17.json"), async (step) => {
  await step("types and unit tests of the page", async () => {
    const web = join(root, "web"), tool = (...path) => join(web, "node_modules", ...path);
    await buildWeb();
    await run(process.execPath, [tool("typescript", "bin", "tsc"), "--noEmit"], { cwd: web, capture: true });
    return (await run(process.execPath, [tool("vitest", "vitest.mjs"), "run"], { cwd: web, capture: true, env: { NO_COLOR: "1" } })).stdout.match(/Tests .*/)[0].replace(/\s+/g, " ");
  });
  const engines = {};
  await step("Chromium: nine sizes with a scanner, the tour by keyboard with every picture hidden, focus, dead buttons, little data, high contrast", async () => (engines.chromium = await designPage("design")));
  // The other two are checked where they are installed. Where not, that is said and not counted as passed.
  for (const [name, engine] of [["design-firefox", "Firefox"], ["design-webkit", "WebKit"]])
    await step(`${engine}: nine sizes and the keyboard`, async () => (engines[engine] = await designPage(name)));
  await step("the first load stays small, on a phone and on a laptop", async () => {
    const { browser, found } = await firstLoad();
    for (const [name, f] of Object.entries(found)) expect(f.total < LIMIT, `${name}: ${f.total} bytes`);
    expect(found.phone.medianUsefulMs < 5000 && found.laptop.medianUsefulMs < 2000, JSON.stringify(found));
    mkdirSync(join(root, "evidence", "design"), { recursive: true });
    writeFileSync(join(root, "evidence", "design", "first-load.json"), `${JSON.stringify({ browser, measuredAt: new Date().toISOString(), conditions, found }, null, 1)}\n`);
    return found;
  });
  await step("the pictures from before and after are there, and the review names them", async () => {
    const text = readFileSync(join(root, "docs", "DESIGN_REVIEW.md"), "utf8"), pictures = [...text.matchAll(/\]\((images\/review\/[\w-]+\.png)\)/g)].map((m) => m[1]);
    const pairs = pictures.filter((p) => p.endsWith("-before.png")).map((p) => [p, p.replace("-before", "-after")]);
    expect(pairs.length >= 3 && pairs.every((p) => p.every((f) => pictures.includes(f) && existsSync(join(root, "docs", f)))), `pairs: ${JSON.stringify(pairs)}`);
    return pairs.map(([a, b]) => { const [x, y] = [a, b].map((f) => png(join(root, "docs", f))); expect(x === y, `${a} is ${x}, ${b} is ${y}`); return `${a}, ${b}, ${x}`; });
  });
  await step("nine pages made worse are each caught", async () => {
    const results = await designSabotage();
    expect(results.length === 9 && results.every((r) => r.caught), JSON.stringify(results, null, 2));
    return results;
  });
});
