import { createHash } from "node:crypto";
import { describe, expect, it } from "vitest";
import { backoff, type Io, SILENCE_MS } from "../src/lib/link";
import { type Watched, watchRun } from "../src/lib/spectator";
import { type Index, parsePart } from "../src/lib/recording";
import { apply, digest, parseMessage, parseSnapshot, recount, rows, type SeatEvent, viewAt } from "../src/lib/stream";
import { recorded, schema, timelineOf, whole } from "./files";

const validate = schema("stream");
const index = recorded("audience-smoke", "recording.json") as Index, first = recorded("audience-smoke", "stream/000.json"), run = index.runId;
const all = await whole(timelineOf("audience-smoke"));
/** A snapshot as the service would send it after so many changes. */
const snapshotAt = (n: number) => {
  const at = apply(all.start, all.events.slice(0, n)).view, seats = [...at.seats.values()];
  const hash = createHash("sha256").update(seats.map((x) => `${x.seatId} ${x.state} ${x.version} ${x.holdId ?? "-"} ${x.buyer ?? "-"}\n`).join("")).digest("hex");
  return { schema: 1, runId: run, cursor: String(n), startedAt: all.start.startedAt, elapsedMs: at.elapsedMs, counts: at.counts, seats, digest: hash };
};
const raw = { events: index.stream!.chunks.flatMap((c) => recorded("audience-smoke", c.path).events) as any[], end: snapshotAt(all.events.length) as any };
const wire = (events: any[]) => ({ schema: 1, type: "events", runId: run, cursor: events.at(-1).cursor, sentAt: raw.end.startedAt, events });
const say = (type: string, cursor: number, more = {}) => ({ schema: 1, type, runId: run, cursor: String(cursor), sentAt: raw.end.startedAt, ...more });

describe.each(["audience-smoke", "audience-stopped"])("%s", async (name) => {
  const trace = recorded(name, "trace.json"), about = recorded(name, "recording.json") as Index, s = await whole(timelineOf(name));

  it("matches the published schema and belongs to the run beside it", () => {
    for (const c of about.stream!.chunks) expect(validate(recorded(name, c.path)), JSON.stringify(validate.errors?.slice(0, 3))).toBe(true);
    expect([about.source, about.revision, about.runId]).toEqual(["measured", trace.revision, trace.runId]);
  });

  it("rebuilds the hash that the service and the separate check made", async () => {
    expect(await digest(apply(s.start, s.events).view.seats.values())).toBe(about.stream!.digest);
  });

  it("gives the same seats for a moment however one gets there", () => {
    let view = s.start;
    for (const e of s.events) {
      view = apply(view, [e]).view;
      expect(recount(view.seats.values())).toEqual({ available: view.counts.available, held: view.counts.held, paying: view.counts.paying, sold: view.counts.sold });
    }
    expect(view).toEqual(viewAt(s.start, s.events, Infinity));
    expect(viewAt(s.start, s.events, -1)).toEqual(s.start);
    expect(rows(view).map(([row, seats]) => [row, seats.length])).toEqual([["C", 40], ["D", 40]]);
  });

  it("sold exactly the seats that buyers walked away with", () => {
    const bought = trace.actors.filter((a: any) => a.outcome === "booked").map((a: any) => a.seatId).sort();
    const sold = [...viewAt(s.start, s.events, Infinity).seats.values()].filter((x) => x.state === "CONFIRMED").map((x) => x.seatId);
    expect(sold.filter((id) => bought.includes(id)).sort()).toEqual(bought); // others may have paid after they were cut off
    if (name === "audience-smoke") expect(sold).toHaveLength(bought.length);
  });
});

describe("the reducer", () => {
  const s = all, [first, second, third] = s.events as [SeatEvent, SeatEvent, SeatEvent];

  it("changes nothing for an event it has", () => {
    const { view } = apply(s.start, [first, second]);
    const again = apply(view, [first, second, first]);
    expect(again).toMatchObject({ known: 3, applied: [], gap: false });
    expect(again.view).toBe(view);
    expect(apply(view, [second, third])).toMatchObject({ known: 1, applied: [third], view: { cursor: 3 } });
  });

  it("stops at a gap and keeps what came before it", () => {
    const r = apply(s.start, [first, third]);
    expect(r).toMatchObject({ gap: true, applied: [first], view: { cursor: 1 } });
    expect(apply(r.view, [second, third]).view).toEqual(apply(s.start, [first, second, third]).view);
  });

  it("leaves the view it was given alone", () => {
    const before = structuredClone(s.start);
    apply(s.start, s.events);
    expect(s.start).toEqual(before);
  });

  it("refuses a change that does not fit the seat", () => {
    expect(() => apply(s.start, [{ ...first, version: 2 }])).toThrow(/cannot go to version 2/);
    expect(() => apply(s.start, [{ ...first, seatId: "Y-40" }])).toThrow(/Y-40/);
  });
});

describe("what arrives is checked", () => {
  const good = wire(raw.events.slice(0, 3));
  it("accepts what the schema accepts", () => {
    for (const m of [good, say("hello", 5), say("beat", 5), say("resync", 5, { reason: "too_slow" })]) {
      expect(validate(m), JSON.stringify(validate.errors?.slice(0, 3))).toBe(true);
      expect(parseMessage(m, run).type).toBe(m.type);
    }
  });
  it.each<[string, (m: any) => void]>([
    ["another run", (m) => { m.runId = "run_aaaaaaaaaaaaaaaa"; }],
    ["another format", (m) => { m.schema = 2; }],
    ["an unknown type", (m) => { m.type = "surprise"; }],
    ["a cursor that is a number", (m) => { m.cursor = 3; }],
    ["a cursor too large to be exact", (m) => { m.cursor = "99999999999999999"; }],
    ["no events", (m) => { m.events = []; }],
    ["events out of order", (m) => { m.events.reverse(); }],
    ["a gap within a message", (m) => { m.events.splice(1, 1); }],
    ["an impossible change", (m) => { m.events[0].to = "CONFIRMED"; }],
    ["a time that is none", (m) => { m.events[0].decidedAt = "yesterday"; }],
    ["a missing version", (m) => { delete m.events[0].version; }],
  ])("refuses %s", (_, damage) => {
    const copy = structuredClone(good);
    damage(copy);
    expect(() => parseMessage(copy, run)).toThrow(/makes no sense/);
  });
  it.each<[string, (s: any) => void]>([
    ["counts that do not add up", (s) => { s.counts.sold--; }],
    ["a seat twice", (s) => { s.seats[1] = s.seats[0]; }],
    ["a sold seat without an owner", (s) => { delete s.seats.find((x: any) => x.state === "CONFIRMED").buyer; }],
    ["no seats", (s) => { s.seats = []; }],
  ])("refuses a snapshot with %s", (_, damage) => {
    const copy = structuredClone(raw.end);
    expect(parseSnapshot(copy, run).cursor).toBe(raw.events.length);
    damage(copy);
    expect(() => parseSnapshot(copy, run)).toThrow(/makes no sense/);
  });
  it.each<[string, (s: any) => void]>([
    ["a missing event", (s) => s.events.splice(10, 1)],
    ["a cut-off ending", (s) => s.events.pop()],
    ["another buyer", (s) => { s.events.at(-1).buyer = "somebody"; }],
    ["other seats at its start", (s) => { s.start.seats[0].version = 1; }],
    ["another run", (s) => { s.runId = "run_aaaaaaaaaaaaaaaa"; }],
  ])("refuses a part of a recording with %s", async (_, damage) => {
    const copy = structuredClone(first);
    await expect(parsePart(copy, index, 0)).resolves.toBeTruthy();
    damage(copy);
    await expect(parsePart(copy, index, 0)).rejects.toThrow(/makes no sense/);
  });
});

// The connection, against a service made of the recorded events. Time only
// passes when a test says so.
// Digests are computed on another thread. How long that takes depends on what
// else the computer is doing, so the tests wait for them and not for some time.
let digesting = 0;
const compute = crypto.subtle.digest.bind(crypto.subtle);
crypto.subtle.digest = (...args) => { digesting++; return compute(...args).finally(() => { digesting--; }); };

function stage() {
  let clock = 0, timers: { at: number; then: () => void }[] = [];
  const s = {
    end: 0, sockets: [] as { path: string; socket: any; closed: boolean }[], reads: 0, refuse: false, seen: undefined as unknown as Watched,
    io: {
      open(path: string) {
        const one = { path, closed: false, socket: { onopen: null, onmessage: null, onclose: null, close() { one.closed = true; } } as any };
        s.sockets.push(one);
        return one.socket;
      },
      wait(ms: number, then: () => void) { const t = { at: clock + ms, then }; timers.push(t); return () => { timers = timers.filter((x) => x !== t); }; },
      random: () => 1,
    } satisfies Io,
    read: async () => {
      s.reads++;
      if (s.refuse) throw new Error("no answer");
      return snapshotAt(s.end);
    },
    get now() { return s.sockets.at(-1)!; },
    tell: (m: unknown) => s.now.socket.onmessage?.({ data: typeof m === "string" ? m : JSON.stringify(m) }),
    events: (from: number, to: number) => s.tell(wire(raw.events.slice(from - 1, to))),
    async settle() { for (let i = 0; i < 20; i++) { await new Promise((ok) => setImmediate(ok)); if (digesting) i = 0; } },
    async pass(ms: number) {
      for (const until = clock + ms; ;) {
        const next = timers.filter((t) => t.at <= until).sort((a, b) => a.at - b.at)[0];
        clock = next?.at ?? until;
        if (!next) return s.settle();
        timers = timers.filter((t) => t !== next);
        next.then();
        await s.settle();
      }
    },
    stop: () => {},
    timers: () => timers.length,
  };
  s.stop = watchRun(run, (w) => { s.seen = w; }, { read: s.read, io: s.io, now: () => clock });
  return s;
}

describe("a spectator", () => {
  it("reads a snapshot, then follows from its cursor", async () => {
    const s = stage();
    s.end = 0;
    await s.settle();
    expect(s.now.path).toBe(`/v1/runs/${run}/stream?after=0`);
    s.tell(say("hello", 0));
    s.events(1, 4);
    expect(s.seen).toMatchObject({ link: "live", received: 4, view: { cursor: 4 }, lag: { count: 4 } });
    s.stop();
    expect([s.now.closed, s.timers()]).toEqual([true, 0]);
  });

  it("F16: a broken connection continues where it was, without a snapshot", async () => {
    const s = stage();
    await s.settle();
    s.events(1, 4);
    s.now.socket.onclose();
    expect(s.seen.link).toBe("lost");
    await s.pass(300);
    expect([s.sockets.length, s.now.path, s.reads]).toEqual([2, `/v1/runs/${run}/stream?after=4`, 1]);
    s.events(3, 8); // two of them came before
    expect(s.seen).toMatchObject({ link: "live", received: 8, known: 2, gaps: 0, resyncs: 0, view: { cursor: 8 } });
  });

  it("F16: a missing message is noticed and asked for", async () => {
    const s = stage();
    await s.settle();
    s.events(1, 4);
    s.events(7, 9);
    expect(s.seen).toMatchObject({ gaps: 1, link: "lost", view: { cursor: 4 } });
    await s.pass(300);
    expect(s.now.path).toMatch(/after=4$/);
    s.events(5, 9);
    s.tell(say("beat", 12)); // three more should have been here
    expect(s.seen).toMatchObject({ gaps: 2, link: "lost", view: { cursor: 9 } });
  });

  it.each([["told to", say("resync", 4, { reason: "too_slow" })], ["the data is damaged", "{"], ["it is about another run", { ...say("beat", 4), runId: "run_aaaaaaaaaaaaaaaa" }]])("starts over from a snapshot when %s", async (_, m) => {
    const s = stage();
    await s.settle();
    s.events(1, 4);
    s.end = 20;
    s.tell(m);
    await s.pass(300);
    if (m === "{") await s.pass(3000);
    expect(s.now.path).toMatch(m === "{" ? /after=(4|20)$/ : /after=20$/);
    s.events(s.seen.view!.cursor + 1, 25);
    expect(s.seen).toMatchObject({ link: "live", view: { cursor: 25 } });
  });

  it("gives up on a silent line, and shows snapshots while no line can be had", async () => {
    const s = stage();
    await s.settle();
    s.events(1, 4);
    await s.pass(SILENCE_MS - 1);
    expect(s.seen.link).toBe("live");
    await s.pass(1);
    expect([s.seen.link, s.sockets[0]!.closed]).toEqual(["lost", true]);
    s.end = 30;
    for (let i = 0; i < 6; i++) { await s.pass(5000); if (!s.now.closed) s.now.socket.onclose?.(); await s.settle(); }
    expect(s.seen).toMatchObject({ link: "lost", view: { cursor: 30 } });
  });

  it("waits for a service that does not answer, longer each time", async () => {
    const s = stage();
    s.refuse = true;
    await s.pass(60_000);
    expect(s.reads).toBeLessThan(18);
    s.refuse = false;
    for (let i = 0; i < 50 && !s.sockets.length; i++) await s.pass(100);
    s.tell(say("hello", 0));
    expect(s.seen).toMatchObject({ link: "live" });
    expect([0, 1, 2, 5, 50].map((n) => backoff(n, 1))).toEqual([250, 500, 1000, 5000, 5000]);
    expect(backoff(50, 0)).toBe(2500);
  });

  it("compares its seats with the service while it is quiet, and repairs a difference", async () => {
    const s = stage();
    await s.settle();
    // The wrong name is on a claim. On any later change it would not fit the seat, and be noticed at once.
    const n = raw.events.findIndex((e: any, i: number) => i > 5 && e.from === "AVAILABLE");
    s.events(1, n);
    s.end = n;
    s.tell(say("beat", n));
    await s.settle();
    expect(s.seen).toMatchObject({ checked: n, resyncs: 0 });
    const reads = s.reads;
    s.tell(say("beat", n));
    await s.settle();
    expect(s.reads).toBe(reads); // nothing new, nothing to compare
    const wrong = structuredClone(raw.events[n]);
    wrong.buyer = "nobody";
    s.tell(wire([wrong]));
    s.end = n + 1;
    s.tell(say("beat", n + 1));
    await s.settle();
    expect(s.seen).toMatchObject({ resyncs: 1, view: { cursor: n + 1 } });
    expect(await digest(s.seen.view!.seats.values())).toBe((await s.read()).digest);
  });
});
