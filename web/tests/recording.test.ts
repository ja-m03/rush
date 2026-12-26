import { createHash } from "node:crypto";
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import { read } from "../src/components/Origin";
import { decisions } from "../src/components/Tour";
import { formatPlace, NO_SEAT, parsePlace, stops } from "../src/lib/place";
import { frameAt, frames } from "../src/lib/playback";
import { card, catalog, examine, type Index, largest, open, parsePart, type Timeline } from "../src/lib/recording";
import { apply, digest, viewAt } from "../src/lib/stream";
import { parseRun } from "../src/lib/trace";
import { recorded, root, schema, timelineOf, whole } from "./files";

const crowds = catalog.filter((c) => c.scene === "crowd").map((c) => c.name);
const path = (name: string, file: string) => join(root, "evidence", "recordings", ...name.split("/"), ...file.split("/"));
const sha = (raw: Buffer) => createHash("sha256").update(raw).digest("hex");

describe("the catalog", () => {
  it("names exactly the recordings in the project, by their digest", () => {
    expect(catalog.map((c) => c.name)).toEqual(["duel-baseline", "duel-protected", "waiting-room", "audience-smoke", "audience-stopped", "audience-show", ...["rivals", "double-click", "late-approval", "lost-reply", "worker-restart", "spectator"].map((d) => `drills/${d}`)]);
    for (const c of catalog) expect(sha(readFileSync(path(c.name, "recording.json"))), c.name).toBe(c.sha256);
  });
  it.each(catalog.map((c) => c.name))("%s has a valid index, and files that match it", (name) => {
    const validate = schema("recording"), index = recorded(name, "recording.json") as Index;
    expect(validate(index), JSON.stringify(validate.errors?.slice(0, 3))).toBe(true);
    expect([index.source, index.verdict]).toEqual(["measured", index.expected]);
    for (const f of index.files) { const raw = readFileSync(path(name, f.path)); expect([f.path, raw.length, sha(raw)]).toEqual([f.path, f.bytes, f.sha256]); }
  });
  it("never calls the failed baseline a success", () => expect([card("duel-baseline")!.verdict, card("audience-stopped")!.verdict]).toEqual(["OVERSOLD", "INCOMPLETE"]));
});

describe.each(crowds)("moving through %s", async (name) => {
  const index = recorded(name, "recording.json") as Index, all = await whole(timelineOf(name));
  let random = 11;
  const next = (max: number) => (random = (random * 48271) % 2147483647) % max;
  /** A visitor with nothing loaded, who jumps straight to a moment. */
  const jump = async (ms: number) => {
    const asked: string[] = [], t = timelineOf(name, (p) => { asked.push(p); return recorded(name, p); });
    return { view: await t.at(ms), asked, t };
  };

  it("any moment needs one part and equals a replay from the beginning", async () => {
    for (let i = 0; i < 40; i++) {
      const e = all.events[next(all.events.length)]!, ms = e.elapsedMs + [-1, 0, 1][i % 3]!, { view, asked } = await jump(ms), plain = viewAt(all.start, all.events, ms);
      expect(asked).toHaveLength(1);
      expect([view.cursor, view.counts, [...view.seats].sort()]).toEqual([plain.cursor, plain.counts, [...plain.seats].sort()]);
      expect(await digest(view.seats.values())).toBe(await digest(plain.seats.values()));
    }
  });
  it("every part begins with the seats that the parts before it lead to", async () => {
    let view = all.start;
    for (const [i, c] of index.stream!.chunks.entries()) {
      const part = await parsePart(recorded(name, c.path), index, i);
      expect(part.start.seats).toEqual(view.seats);
      view = apply(view, part.events).view;
      expect(await digest(view.seats.values())).toBe(c.digest);
    }
    expect([await digest(view.seats.values()), view.counts, String(view.cursor), view.elapsedMs]).toEqual([index.stream!.digest, index.stream!.counts, index.stream!.cursor, index.stream!.elapsedMs]);
  });
  it("one step forward or back changes the seats at exactly one moment, over the edges of parts too", async () => {
    const { t } = await jump(0), edges = index.stream!.chunks.slice(1).map((c) => c.fromMs);
    for (const ms of [...edges.flatMap((x) => [x - 1, x]), ...Array.from({ length: 30 }, () => next(index.stream!.elapsedMs))]) {
      const here = await t.at(ms), later = t.beside(ms, true);
      if (later === undefined) { expect(here.cursor).toBe(all.events.length); continue; }
      expect(later).toBe(all.events[here.cursor]!.elapsedMs);
      expect((await t.at(later)).cursor).toBeGreaterThan(here.cursor);
      const back = t.beside(ms, false);
      if (back !== undefined) expect((await t.at(back)).cursor).toBeLessThan(here.cursor);
    }
  });
});

describe.each(["duel-baseline", "duel-protected"])("every step of %s", (name) => {
  const { trace } = parseRun(recorded(name, "trace.json"), recorded(name, "report.json"));
  it("leads to the same picture forwards, backwards and at random", () => {
    const played = frames(trace), order = [...played.keys()];
    for (const n of [...order, ...order.toReversed(), ...order.map((x) => (x * 7) % order.length)]) expect(frameAt(trace, n)).toEqual(played[n]);
    // Whatever becomes true stays true, and each step belongs to one buyer.
    played.slice(1).forEach((f, i) => {
      const before = played[i]!, step = trace.steps[i]!;
      expect(f.promises.slice(0, before.promises.length)).toEqual(before.promises);
      for (const b of trace.buyers) if (b.buyerId !== step.buyerId) expect(f.buyers[b.buyerId]).toBe(before.buyers[b.buyerId]);
    });
  });
});

it("the tour stops where the database decided: one held, one refused after waiting", () => {
  const { won, lost } = decisions(parseRun(recorded("duel-protected", "trace.json"), recorded("duel-protected", "report.json")).trace)!;
  expect([won.outcome, lost.outcome]).toEqual(["held", "unavailable"]);
  expect(won.buyerId).not.toBe(lost.buyerId);
  expect(lost.rowWaitUs).toBeGreaterThan(0);
  expect(decisions(parseRun(recorded("duel-baseline", "trace.json"), recorded("duel-baseline", "report.json")).trace)).toBeUndefined();
});

describe("an address", () => {
  it.each([
    ["", {}], ["?run=duel-protected&step=9", { run: "duel-protected", step: 9 }], ["?run=drills/lost-reply&step=0", { run: "drills/lost-reply", step: 0 }],
    ["?run=audience-show&ms=4200&seat=K-12", { run: "audience-show", ms: 4200, seat: "K-12" }], ["?run=audience-smoke&seat=none", { run: "audience-smoke", seat: NO_SEAT }],
    ["?run=waiting-room&ms=750", { run: "waiting-room", ms: 750 }], ["?tour=3", { tour: 3, run: "drills/lost-reply" }], ["?tour=4&run=audience-stopped", { tour: 4, run: "audience-stopped" }], ["?utm_source=x", {}],
  ])("%s", (text, place) => {
    expect(parsePlace(text)).toEqual({ place, ignored: [] });
    expect(parsePlace(formatPlace(place as never))).toEqual({ place, ignored: [] });
  });
  it.each([
    ["?run=../../etc/passwd&step=3", {}, 2], ["?run=<img src=x onerror=alert(1)>", {}, 1], ["?run=duel-protected&run=duel-baseline", {}, 1], ["?run=duel-protected&step=-1", { run: "duel-protected" }, 1],
    ["?run=duel-protected&step=1e3", { run: "duel-protected" }, 1], ["?run=duel-protected&step=", { run: "duel-protected" }, 1], ["?run=duel-protected&ms=5&seat=C-07", { run: "duel-protected" }, 2], ["?run=audience-show&step=5", { run: "audience-show" }, 1],
    ["?run=audience-show&ms=99999999999999999999", { run: "audience-show" }, 1], ["?run=audience-show&ms=1.5", { run: "audience-show" }, 1], ["?run=audience-show&seat=Z-99", { run: "audience-show" }, 1], ["?run=audience-show&seat=c-07", { run: "audience-show" }, 1],
    ["?tour=9", {}, 1], ["?tour=1&run=audience-show&ms=5", { tour: 1, run: "duel-baseline" }, 2], ["?step=4", {}, 1], ["?run=__proto__", {}, 1], ["?run=%E0%A4%A", {}, 1], ["?run=recording.json", {}, 1], [`?run=${"a".repeat(1e6)}`, {}, 1],
  ])("keeps only what makes sense: %#", (text, place, ignored) => {
    const p = parsePlace(text);
    expect(p.place).toEqual(place);
    expect(p.ignored).toHaveLength(ignored);
    for (const word of p.ignored) expect(text).not.toContain(word); // named, and never repeated
  });
  it("leads the tour through recordings that exist, the largest crowd at the end", () => {
    expect(stops.map((s) => card(s.run)?.scene)).toEqual(["duel", "duel", "drill", "crowd"]);
    expect(largest!.planned).toBe(Math.max(...catalog.filter((c) => c.complete).map((c) => c.planned!)));
  });
});

describe("F20: a browser that gets damaged files", () => {
  afterEach(() => { vi.unstubAllGlobals(); vi.resetModules(); });
  /** A fresh page whose files come from the project, after somebody changed them. */
  async function page(damage: (file: string, raw: Buffer) => Buffer | undefined) {
    vi.stubGlobal("fetch", async (url: string) => {
      const file = url.replace(/^\/recordings\//, ""), at = join(root, "evidence", "recordings", ...file.split("/")), raw = existsSync(at) ? damage(file, readFileSync(at)) : undefined;
      return raw ? new Response(new Uint8Array(raw)) : new Response("", { status: 404 });
    });
    return (await import("../src/lib/recording")) as { examine: typeof examine; open: typeof open };
  }
  it.each(catalog.map((c) => c.name))("%s passes its examination untouched", async (name) => {
    const found = await (await page((_, raw) => raw)).examine(name, read);
    expect(found).toHaveLength(recorded(name, "recording.json").stream ? 4 : 2);
  });
  const swap = (raw: Buffer, from: RegExp, to: string) => Buffer.from(raw.toString().replace(from, to));
  it.each<[string, string, (raw: Buffer) => Buffer | undefined, RegExp]>([
    ["cut off", "audience-smoke/stream/000.json", (raw) => raw.subarray(0, raw.length - 200), /^Incomplete evidence\. stream\/000\.json of audience-smoke has [\d,]+ bytes and should have/],
    ["another order in a buyer's account", "audience-smoke/trace.json", (raw) => swap(raw, /"orderId":"ord_\w{16}"/, `"orderId":"ord_${"z".repeat(16)}"`), /Incomplete evidence\. trace\.json of audience-smoke was changed/],
    ["another order on a receipt", "audience-smoke/seats/C.json", (raw) => swap(raw, /"orderId":"ord_\w{16}"/, `"orderId":"ord_${"z".repeat(16)}"`), /seats\/C\.json of audience-smoke was changed/],
    ["missing", "audience-smoke/seats/D.json", () => undefined, /seats\/D\.json of audience-smoke is missing/],
    ["another index", "audience-smoke/recording.json", (raw) => swap(raw, /"seed": 42/, '"seed": 43'), /recording\.json of audience-smoke was changed/],
  ])("%s", async (_, file, damage, says) => {
    const p = await page((f, raw) => (f === file ? damage(raw) : raw));
    await expect(p.examine("audience-smoke", read)).rejects.toThrow(says);
    if (!file.includes("recording.json")) await expect(p.open("audience-smoke")).resolves.toBeTruthy(); // the rest is still there
  });
  it("without digests, what the files say has to agree", async () => {
    vi.stubGlobal("crypto", {});
    const order = `"orderId":"ord_${"z".repeat(16)}"`, damaged = async (file: string) => (await page((f, raw) => (f === `audience-smoke/${file}` ? swap(raw, /"orderId":"ord_\w{16}"/, order) : raw))).examine("audience-smoke", read);
    await expect((await page((_, raw) => raw)).examine("audience-smoke", read)).resolves.toHaveLength(4);
    vi.resetModules();
    await expect(damaged("trace.json")).rejects.toThrow(/a buyer holds an order that the seat does not know/);
    vi.resetModules();
    await expect(damaged("seats/C.json")).rejects.toThrow(/receipt|order/);
    // Every step that the page plays, too. The first mention is in a step, the receipts stay as they were.
    for (const name of ["duel-baseline", "duel-protected", "drills/lost-reply"]) {
      vi.resetModules();
      const changed = (await page((f, raw) => (f === `${name}/trace.json` ? swap(raw, /ord_\w{16}/, `ord_${"z".repeat(16)}`) : raw))).examine(name, read);
      await expect(changed, name).rejects.toThrow(/order/);
    }
  });
});

// The gate names a run it has just exported, and what its database says about every seat.
const { RUSH_EXPORTED: exported, RUSH_BOOKED: booked } = process.env;
it.runIf(exported && booked)("the end of the playback is what the source run has in its database", async () => {
  const read = (p: string) => JSON.parse(readFileSync(join(exported!, ...p.split("/")), "utf8")), index = read("recording.json") as Index;
  const { Timeline: T } = await import("../src/lib/recording"), t: Timeline = new T(index, async (p) => read(p));
  const end = await t.at(Infinity), rows = JSON.parse(readFileSync(booked!, "utf8")) as { runId: string; seats: unknown[] };
  expect(rows.runId).toBe(index.runId);
  expect([...end.seats.values()].sort((a, b) => (a.seatId < b.seatId ? -1 : 1)).map((s) => ({ seatId: s.seatId, state: s.state, version: s.version, holdId: s.holdId ?? null, buyer: s.buyer ?? null }))).toEqual(rows.seats);
});
