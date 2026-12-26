import { readdirSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { parseCrowd, soldTwice } from "../src/lib/crowd";
import { agree, changeOf, entries, find, groupBy, lookOf, momentOf, type Names, parseEvidence, parseHistory, parseRow, refusals, standing, unsettled } from "../src/lib/evidence";
import { apply, eventOf, type SeatEvent, type View, viewAt } from "../src/lib/stream";
import { recorded, root, schema, timelineOf, whole } from "./files";

const validate = schema("seat-evidence");
const nobody: Names = new Map();

describe.each(["audience-smoke", "audience-stopped", "audience-show"])("%s", async (name) => {
  const trace = recorded(name, "trace.json"), t = timelineOf(name), s = await whole(t), final = viewAt(s.start, s.events, Infinity);
  const files = readdirSync(join(root, "evidence", "recordings", name, "seats")).map((f) => recorded(name, `seats/${f}`));

  it("has evidence for every seat on sale, which tells the same story as the stream", () => {
    const changes = groupBy(s.events, (e) => e.seatId), told = new Set<string>();
    for (const f of files) {
      expect(validate(f), JSON.stringify(validate.errors?.slice(0, 3))).toBe(true);
      expect([f.source, f.revision]).toEqual(["measured", trace.revision]);
      for (const [id, e] of parseRow(f, trace.runId, f.row)) {
        told.add(id);
        expect(f.seats[id].changes.map(eventOf)).toEqual(changes.get(id) ?? []);
        const mine = (changes.get(id) ?? []).map(changeOf);
        agree(mine, e);
        expect(e.receipts).toHaveLength(final.seats.get(id)!.state === "CONFIRMED" ? 1 : 0);
        expect(unsettled(e)).toBe(false);
        // Every change and nothing twice, in the order of the seat's versions.
        const list = entries(mine, e, Infinity, nobody, String);
        expect(list.filter((x) => x.version).map((x) => x.version)).toEqual(mine.map((_, i) => i + 1));
        expect(new Set(list.map((x) => x.key)).size).toBe(list.length);
      }
    }
    expect([...told].sort()).toEqual([...s.start.seats.keys()].sort());
  });

  it("has no time zone and no secrets in it", () => {
    const text = files.map((f) => JSON.stringify(f)).join();
    expect(text).not.toMatch(/\d[+-]\d\d:\d\d"/);
    expect(text).not.toMatch(/session|token|backendPid|idempotency/i);
  });

  it("finds the same seats as a replay from the beginning, wherever one jumps to", async () => {
    const last = s.events.at(-1)!.elapsedMs;
    let random = 7;
    for (let i = 0; i < 200; i++) {
      random = (random * 48271) % 2147483647;
      const ms = i % 5 === 0 ? s.events[random % s.events.length]!.elapsedMs : (random % (last + 200)) - 100;
      const mine = await t.at(ms), plain = viewAt(s.start, s.events, ms);
      expect([mine.cursor, mine.counts, [...mine.seats]]).toEqual([plain.cursor, plain.counts, [...plain.seats]]);
    }
  });

  it("shows a change on the map when somebody goes to its time", async () => {
    const start = Date.parse(trace.recordedAt), offset = start - t.startedAt;
    let early = 0;
    for (const e of s.events) {
      const c = changeOf(e), ms = momentOf(c, start, offset);
      if (c.at - start < e.elapsedMs - offset) early++; // the time it was decided would have been too soon
      expect((await t.at(offset + ms)).seats.get(e.seatId)!.version, `${e.seatId} version ${e.version}`).toBeGreaterThanOrEqual(e.version);
    }
    if (name === "audience-show") expect(early).toBeGreaterThan(0); // so this test has something to find
  });

  it("was never sold twice", () => expect(soldTwice(parseCrowd(trace, recorded(name, "report.json"))).size).toBe(0));
});

describe("one seat's story", async () => {
  const trace = recorded("audience-smoke", "trace.json"), s = await whole(timelineOf("audience-smoke")), bySeat = groupBy(s.events, (e) => e.seatId);
  const evidence = new Map(["C", "D"].flatMap((r) => [...parseRow(recorded("audience-smoke", `seats/${r}.json`), trace.runId, r)]));
  const names: Names = new Map(trace.actors.map((a: any) => [a.buyerId.slice(6), a.name]));
  const story = (id: string, until = Infinity) => entries((bySeat.get(id) ?? []).map(changeOf), evidence.get(id), until, names, (t) => `<${t}>`);

  it("names the buyer, both deadlines, the order and the payment", () => {
    const list = story("C-07"), sale = evidence.get("C-07")!, hold = sale.holds.at(-1)!;
    expect(list.at(0)).toMatchObject({ text: expect.stringMatching(/^Held for \w+ \(\d{3}\)$/), detail: `Has to start paying before <${Date.parse(sale.holds[0]!.expiresAt)}>`, version: 1 });
    const sold = list.find((e) => e.text.includes("Sold to"))!;
    expect(sold.codes).toContainEqual(["Order", sale.receipts[0]!.orderId]);
    expect(sold.codes).toContainEqual(["Hold", hold.holdId]);
    expect(list.at(-1)).toMatchObject({ text: "Payment collected", codes: expect.arrayContaining([["Provider's record", sale.payments.at(-1)!.effectId]]) });
  });

  it("knows nothing of what comes later", () => {
    const all = story("C-07"), second = story("C-07", all[1]!.at);
    expect(second).toEqual(all.slice(0, 2));
    expect(story("C-07", all[0]!.at - 1)).toEqual([]);
    const e = evidence.get("C-07")!, half = Date.parse(refusals(e, Infinity)[0]!.decidedAt);
    expect(refusals(e, half).length).toBeLessThan(refusals(e, Infinity).length + 1);
    expect(refusals(e, half - 1)).toHaveLength(0);
  });

  it("shows a seat that came back and was sold again", () => {
    const id = [...bySeat].find(([, all]) => all.some((e) => e.kind === "payment.declined") && all.at(-1)!.kind === "seat.confirmed")![0];
    expect(story(id).map((e) => e.text).join()).toMatch(/declined\. Free again.*Held for.*Sold to/);
  });

  it("shows a repeated request with its number of repeats", () => {
    const [id, e] = [...evidence].find(([, x]) => x.attempts.some((a) => a.replays > 0))!, n = e.attempts.filter((a) => a.replays > 0).length;
    const again = story(id).filter((x) => x.text.endsWith("asked again"));
    expect(again).toHaveLength(n);
    expect(again[0]!.detail).toMatch(/^Repeated (once|\d+ times) with the same key/);
  });

  it("refuses evidence that tells another story", () => {
    const changes = bySeat.get("C-07")!.map(changeOf), e = evidence.get("C-07")!;
    expect(() => agree(changes, e)).not.toThrow();
    expect(() => agree(changes.slice(1), e)).toThrow(/a change is missing/);
    expect(() => agree(changes, { ...e, receipts: [] })).toThrow(/receipt/);
    expect(() => agree(changes, { ...e, holds: [] })).toThrow(/no hold/);
    expect(() => parseEvidence({ ...e, payments: undefined })).toThrow(/missing/);
    expect(() => parseEvidence({ ...e, attempts: [{ ...e.attempts[0], decidedAt: "soon" }] })).toThrow(/damaged/);
    expect(() => parseRow(recorded("audience-smoke", "seats/C.json"), trace.runId, "D")).toThrow(/another run or row/);
    expect(() => parseHistory({ seatId: "C-08", events: [] }, "C-07")).toThrow(/another seat/);
  });

  it("finds seats by what people type", () => {
    const view = viewAt(s.start, s.events, Infinity), buyer = view.seats.get("C-07")!.buyer!;
    for (const q of ["c7", "C-07", "c 07", " c-7 "]) expect(find(q, view, names)).toEqual({ rows: [], seats: ["C-07"] });
    for (const q of ["c", "row c", "ROW C"]) expect(find(q, view, names)).toEqual({ rows: ["C"], seats: [] });
    expect(find(buyer, view, names).seats).toEqual(["C-07"]);
    expect(find(names.get(buyer)!, view, names).seats).toContain("C-07");
    for (const q of ["", "z9", "c41", "c0", "nobody at all"]) expect(find(q, view, names)).toEqual({ rows: [], seats: [] });
  });
});

describe("how the sale stands", async () => {
  const trace = recorded("audience-smoke", "trace.json"), empty = (await whole(timelineOf("audience-smoke"))).start;
  const seats = ["C-07", "C-08"], begin: View = { ...empty, seats: new Map(seats.map((seatId) => [seatId, { seatId, state: "AVAILABLE", version: 0 }])), counts: { available: 2, held: 0, paying: 0, sold: 0, claims: 0 } };
  let view = begin, cursor = 0;
  const go = (seatId: string, kind: string, from: any, to: any) => {
    const e: SeatEvent = { cursor: ++cursor, eventId: `e${cursor}`, kind, seatId, buyer: "001", from, to, version: view.seats.get(seatId)!.version + 1, holdId: "h", elapsedMs: cursor, decidedAt: empty.startedAt, visibleAt: empty.startedAt };
    view = apply(view, [e]).view;
    return standing(view).state;
  };

  it("is sold out only when every seat is paid for", () => {
    expect(standing(begin).state).toBe("untouched");
    expect(go("C-07", "seat.held", "AVAILABLE", "HELD")).toBe("open");
    expect(go("C-08", "seat.held", "AVAILABLE", "HELD")).toBe("none_free");
    expect(standing(view).text).toContain("may come back");
    expect(go("C-07", "checkout.started", "HELD", "PAYMENT_PENDING")).toBe("none_free");
    expect(go("C-07", "seat.confirmed", "PAYMENT_PENDING", "CONFIRMED")).toBe("none_free");
    expect(go("C-08", "hold.expired", "HELD", "AVAILABLE")).toBe("open"); // it did come back
    go("C-08", "seat.held", "AVAILABLE", "HELD"); go("C-08", "checkout.started", "HELD", "PAYMENT_PENDING");
    expect(go("C-08", "seat.confirmed", "PAYMENT_PENDING", "CONFIRMED")).toBe("sold_out");
  });

  it("names a seat with two order numbers, which the seat itself cannot show", () => {
    const report = recorded("audience-smoke", "report.json"), bad = structuredClone(trace), [a, b] = bad.actors.filter((x: any) => x.outcome === "booked");
    b.seatId = a.seatId;
    expect(() => parseCrowd(bad, report)).toThrow(/sold twice/); // the check would have to say so too
    const judged = parseCrowd(bad, { ...report, verdict: "OVERSOLD", conflictingRefs: [a.orderId, b.orderId] });
    expect([...soldTwice(judged)]).toEqual([a.seatId]);
    expect(lookOf({ seatId: a.seatId, state: "CONFIRMED", version: 3 }, true)).toBe("disputed");
    expect([lookOf(undefined), lookOf({ seatId: "C-07", state: "PAYMENT_PENDING", version: 2 })]).toEqual(["off", "paying"]);
  });
});
