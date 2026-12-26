// Films the finished page while it plays its recordings, for the README. Each
// film is an animated PNG of real screenshots with the time that really passed
// between them. Only the part that changed is stored for each picture.
import { mkdirSync, renameSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join } from "node:path";
import { crc32, deflateSync, inflateSync } from "node:zlib";
import { root } from "./lib.mjs";
import { replay } from "./replay.mjs";
import { buildWeb } from "./web.mjs";

const u32 = (n) => { const b = Buffer.alloc(4); b.writeUInt32BE(n); return b; }, u16 = (n) => { const b = Buffer.alloc(2); b.writeUInt16BE(n); return b; };
const chunk = (type, data) => { const body = Buffer.concat([Buffer.from(type), data]); return Buffer.concat([u32(data.length), body, u32(crc32(body))]); };
const paeth = (a, b, c) => { const p = a + b - c, pa = Math.abs(p - a), pb = Math.abs(p - b), pc = Math.abs(p - c); return pa <= pb && pa <= pc ? a : pb <= pc ? b : c; };

/** The pixels of a screenshot as red, green, blue. */
function decode(png) {
  let at = 8, head, data = [];
  while (at < png.length) { const n = png.readUInt32BE(at), type = png.toString("latin1", at + 4, at + 8), body = png.subarray(at + 8, at + 8 + n); if (type === "IHDR") head = body; if (type === "IDAT") data.push(body); at += n + 12; }
  const width = head.readUInt32BE(0), height = head.readUInt32BE(4), size = head[9] === 6 ? 4 : 3, line = width * size, raw = inflateSync(Buffer.concat(data)), out = Buffer.alloc(line * height);
  if (head[8] !== 8 || ![2, 6].includes(head[9]) || head[12]) throw new Error("not a screenshot this can read");
  for (let y = 0; y < height; y++) {
    const filter = raw[y * (line + 1)], from = y * (line + 1) + 1, to = y * line;
    for (let x = 0; x < line; x++) {
      const a = x >= size ? out[to + x - size] : 0, b = y ? out[to + x - line] : 0, c = y && x >= size ? out[to + x - line - size] : 0;
      out[to + x] = raw[from + x] + [0, a, b, (a + b) >> 1, paeth(a, b, c)][filter];
    }
  }
  const rgb = size === 3 ? out : Buffer.alloc(width * height * 3);
  if (size === 4) for (let i = 0, j = 0; i < out.length; i += 4) { rgb[j++] = out[i]; rgb[j++] = out[i + 1]; rgb[j++] = out[i + 2]; }
  return { width, height, rgb };
}

/** The 256 colors that stand for all others: the frequent ones, then whatever is farthest from them. */
function palette(pictures) {
  const count = new Map();
  for (const { rgb } of pictures) for (let i = 0; i < rgb.length; i += 3) { const c = (rgb[i] << 16) | (rgb[i + 1] << 8) | rgb[i + 2]; count.set(c, (count.get(c) ?? 0) + 1); }
  const known = [...count].sort((a, b) => b[1] - a[1]).map(([c]) => c), far = (a, b) => ((a >> 16) - (b >> 16)) ** 2 + (((a >> 8) & 255) - ((b >> 8) & 255)) ** 2 + ((a & 255) - (b & 255)) ** 2;
  const chosen = known.slice(0, 128), rest = known.slice(128, 6000).map((c) => ({ c, d: Math.min(...chosen.map((k) => far(c, k))) }));
  while (chosen.length < 256 && rest.length) { const next = rest.reduce((a, b) => (b.d > a.d ? b : a)); if (!next.d) break; chosen.push(next.c); for (const r of rest) r.d = Math.min(r.d, far(r.c, next.c)); }
  const near = new Map(chosen.map((c, i) => [c, i]));
  const index = (c) => { let at = near.get(c); if (at === undefined) { let best = Infinity; chosen.forEach((k, i) => { const d = far(c, k); if (d < best) { best = d; at = i; } }); near.set(c, at); } return at; };
  return { colors: Buffer.concat(chosen.map((c) => Buffer.from([c >> 16, (c >> 8) & 255, c & 255]))), index };
}

/** Rows of one rectangle, each point as the number of its color. */
function pack({ width, points }, [left, top, w, h]) {
  const out = Buffer.alloc((w + 1) * h);
  for (let y = 0; y < h; y++) points.copy(out, y * (w + 1) + 1, (top + y) * width + left, (top + y) * width + left + w);
  return deflateSync(out, { level: 9 });
}

function changed(a, b) {
  let left = a.width, right = -1, top = a.height, bottom = -1;
  for (let y = 0, i = 0; y < a.height; y++) for (let x = 0; x < a.width; x++, i++)
    if (a.points[i] !== b.points[i]) { if (x < left) left = x; if (x > right) right = x; if (y < top) top = y; bottom = y; }
  return right < 0 ? null : [left, top, right - left + 1, bottom - top + 1];
}

/** Pictures with the moment each was taken become one file. The last one stays when it has been shown `plays` times. */
export function animate(shots, { plays, rest }) {
  const frames = [], pictures = shots.map((s) => decode(s.png)), { colors, index } = palette(pictures);
  // The first picture is the canvas for all others. If one is cut off, browsers refuse the file or never draw the rest.
  for (const { width, height } of pictures) if (width !== pictures[0].width || height !== pictures[0].height) throw new Error(`a picture of ${width}x${height} among those of ${pictures[0].width}x${pictures[0].height}`);
  let before;
  for (const [k, s] of shots.entries()) {
    const { rgb, ...now } = pictures[k];
    now.points = Buffer.alloc(rgb.length / 3);
    for (let i = 0, j = 0; j < rgb.length; j += 3) now.points[i++] = index((rgb[j] << 16) | (rgb[j + 1] << 8) | rgb[j + 2]);
    pictures[k] = null;
    const area = before ? changed(before, now) : [0, 0, now.width, now.height];
    if (area) { frames.push({ at: s.at, area, data: pack(now, area) }); before = now; }
  }
  let n = 0;
  const parts = [Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk("IHDR", Buffer.concat([u32(before.width), u32(before.height), Buffer.from([8, 3, 0, 0, 0])])), chunk("acTL", Buffer.concat([u32(frames.length), u32(plays)])), chunk("PLTE", colors)];
  frames.forEach((f, i) => {
    const [x, y, w, h] = f.area, ms = i + 1 < frames.length ? frames[i + 1].at - f.at : rest;
    parts.push(chunk("fcTL", Buffer.concat([u32(n++), u32(w), u32(h), u32(x), u32(y), u16(Math.round(ms)), u16(1000), Buffer.from([0, 0])])));
    parts.push(i ? chunk("fdAT", Buffer.concat([u32(n++), f.data])) : chunk("IDAT", f.data));
  });
  return { png: Buffer.concat([...parts, chunk("IEND", Buffer.alloc(0))]), frames: frames.length, seconds: Math.round((frames.at(-1).at - frames[0].at + rest) / 100) / 10 };
}

const films = {
  // Both races as anybody sees them who presses the two yellow buttons.
  race: { size: [1200, 800], address: "", async play(page, until) {
    await page.locator(".story .primary:enabled").first().waitFor();
    await until(900);
    await page.getByRole("button", { name: "Watch the race" }).click();
    await page.getByLabel("Playback speed").first().selectOption({ label: "Twice as fast" });
    await until(page.getByRole("heading", { name: "One seat. Two confirmations." }), 2600);
    await page.getByRole("button", { name: "Run with protection" }).click();
    await until(page.getByRole("heading", { name: "One seat. One order." }), 0);
  } },
  // 1,500 buyers and 1,000 seats, four times as fast as it was.
  venue: { size: [1320, 1000], address: "?run=audience-show&ms=0", part: ".house", async play(page, until, room) {
    await room.getByLabel("Playback speed").selectOption({ label: "4 times faster" });
    await room.getByRole("button", { name: "Play the sale" }).click();
    await until(room.getByRole("button", { name: "Play the sale" }), 0);
  } },
};

export async function film(names = Object.keys(films), { every = 150, dir = join(root, "docs", "images") } = {}) {
  await buildWeb();
  const { chromium } = createRequire(join(root, "web", "package.json"))("@playwright/test"), server = await replay(0), browser = await chromium.launch(), made = [];
  try {
    for (const name of names) {
      const { size: [width, height], address, part, play } = films[name], page = await browser.newPage({ viewport: { width, height } }), shots = [];
      await page.goto(`http://127.0.0.1:${server.address().port}/${address}`);
      const what = part ? page.locator(part).first() : page;
      // The page may still move while it loads, so this looks until the part lies still and is all in the window.
      const visible = (b) => b.y >= 0 && b.y + b.height <= height;
      if (part) for (let last, tries = 0; ; tries++) {
        await what.evaluate((e) => e.scrollIntoView({ block: "center" })); await page.waitForTimeout(1000);
        const box = await what.boundingBox();
        if (visible(box) && last?.y === box.y && last.height === box.height) break;
        if (tries > 20) throw new Error(`${name}: the part never came to rest in the window`);
        last = box;
      }
      const at0 = part ? await what.boundingBox() : { x: 0, y: 0, width, height }, clip = Object.fromEntries(Object.entries(at0).map(([k, v]) => [k, Math.round(v)]));
      const shoot = async () => { const at = performance.now(); if (part) { const box = await what.boundingBox(); if (!visible(box)) throw new Error(`${name}: the part has moved out of the window`); clip.y = Math.round(box.y); } shots.push({ at, png: await page.screenshot({ clip }) }); await page.waitForTimeout(Math.max(0, every - (performance.now() - at))); };
      /** Films until something is there and then a little longer, or only for some time. */
      const until = async (sight, more) => {
        const give = performance.now() + 60_000;
        if (typeof sight !== "number") while (!(await sight.isVisible())) { if (performance.now() > give) throw new Error(`${name}: it never came`); await shoot(); }
        for (const end = performance.now() + (typeof sight === "number" ? sight : more); performance.now() < end;) await shoot();
        await shoot();
      };
      await shoot();
      await play(page, until, what);
      await page.close();
      const { png, ...about } = animate(shots, { plays: 3, rest: 4000 }), file = join(dir, `film-${name}.png`);
      mkdirSync(dirname(file), { recursive: true });
      writeFileSync(`${file}.new`, png); renameSync(`${file}.new`, file);
      made.push({ name, ...about, taken: shots.length, kB: Math.round(png.length / 1000), size: `${clip.width}x${clip.height}` });
    }
  } finally { await browser.close(); server.close(); }
  return made;
}
