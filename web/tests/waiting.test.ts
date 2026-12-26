import { readFileSync } from "node:fs";
import { join } from "node:path";
import Ajv from "ajv";
import addFormats from "ajv-formats";
import { expect, it } from "vitest";
import { changes, countsAt, ending, over, parseRoom, people, type Room, toldAt } from "../src/lib/waiting";

const root = join(import.meta.dirname, "..", "..");
const json = (...path: string[]) => JSON.parse(readFileSync(join(root, ...path), "utf8"));
const report = json("evidence", "recordings", "waiting-room", "report.json");
const room = parseRoom(json("evidence", "recordings", "waiting-room", "trace.json"), report);
const ajv = new Ajv({ allErrors: true });
addFormats(ajv);

it("matches the published schema and is measured", () => {
  const validate = ajv.compile(json("contracts", "waiting-room.schema.json"));
  expect(validate(room), JSON.stringify(validate.errors)).toBe(true);
  expect(room.source).toBe("measured");
});

it("counts the same people at every moment and stays within the limits", () => {
  for (const us of changes(room)) {
    const c = countsAt(room, us);
    expect(c.shopping).toBeLessThanOrEqual(room.slots);
    expect(c.waiting).toBeLessThanOrEqual(room.waitingLimit);
  }
  expect(countsAt(room, room.endUs)).toEqual({ waiting: 0, shopping: 0, sold: room.sales.length });
});

it("tells everybody their own story, and the number ahead only goes down", () => {
  for (const p of people(room)) {
    let ahead = Infinity;
    for (const us of changes(room)) {
      const now = Number(/(\d+) (?:person|people) ahead/.exec(toldAt(room, p, us).text)?.[1] ?? NaN);
      if (Number.isNaN(now)) continue;
      expect(now, `${p.name} at ${us}`).toBeLessThanOrEqual(ahead);
      ahead = now;
    }
    const last = toldAt(room, p, room.endUs);
    if (p.sale) expect(last).toMatchObject({ tone: "good", ref: p.sale.orderId });
    else expect(last.tone).toBe("end");
    expect(ending(p)).not.toBe("");
  }
});

it("does not call a full line a sold seat", () => {
  const p = people(room).find((x) => x.moments[0]?.kind === "line.full")!;
  expect(toldAt(room, p, p.moments[0]!.atUs)).toMatchObject({ title: "The line is full", text: expect.stringContaining("says nothing about the seats") });
  expect(toldAt(room, p, 0).text).toBe(`Arrives after ${(p.moments[0]!.atUs / 1e6).toFixed(2)} s.`);
});

it("does not tell somebody who is paying that they lost", () => {
  const slow = structuredClone(room), sale = slow.sales[0]!, ticket = slow.tickets.find((t) => t.buyerId === sale.buyerId)!;
  Object.assign(ticket, { state: "LAPSED", closedUs: sale.atUs - 1000 });
  const p = people(parseRoom(slow, report)).find((x) => x.id === sale.buyerId)!;
  expect(toldAt(slow, p, sale.atUs - 500)).toMatchObject({ title: "Your turn is over", tone: "plain", text: expect.stringContaining("stays yours") });
  expect([over(p, sale.atUs - 500), over(p, sale.atUs)]).toEqual([false, true]);
  expect(toldAt(slow, p, sale.atUs).tone).toBe("good");
});

const called = (r: Room) => r.tickets.filter((t) => t.calledUs !== undefined);
it.each<[string, (r: Room, check: { checks: { id: string; ok: boolean }[]; runId: string }) => void]>([
  ["somebody who jumped the line", (r) => { called(r).at(-1)!.calledUs = called(r).at(-1)!.joinedUs; }],
  ["too many shoppers", (r) => { r.slots = 1; }],
  ["a missing number", (r) => { r.tickets.splice(3, 1); }],
  ["two tickets for one buyer", (r) => { r.tickets[1]!.buyerId = r.tickets[0]!.buyerId; }],
  ["a seat sold twice", (r) => { r.sales[1]!.seatId = r.sales[0]!.seatId; }],
  ["a sale without a turn", (r) => { r.sales[0]!.buyerId = r.tickets.find((t) => t.calledUs === undefined)!.buyerId; }],
  ["a failed check", (_, c) => { c.checks.find((x) => x.id === "LINE")!.ok = false; }],
  ["the check of another run", (_, c) => { c.runId = "run_2222222222222222"; }],
])("refuses %s", (_, damage) => {
  const copy = structuredClone(room), check = structuredClone(report);
  damage(copy, check);
  expect(() => parseRoom(copy, check)).toThrow(/damaged/);
});
