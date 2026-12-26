import { readFileSync } from "node:fs";
import { join } from "node:path";
import Ajv from "ajv";
import addFormats from "ajv-formats";
import { describe, expect, it } from "vitest";
import { type Crowd, endings, line, parseCrowd, tally, tickAt, verdictWords } from "../src/lib/crowd";

const root = join(import.meta.dirname, "..", "..");
const json = (...path: string[]) => JSON.parse(readFileSync(join(root, ...path), "utf8"));
const ajv = new Ajv({ allErrors: true });
addFormats(ajv);
const validate = ajv.compile(json("contracts", "audience.schema.json"));
const raw = (name: string) => [json("evidence", "recordings", name, "trace.json"), json("evidence", "recordings", name, "report.json")] as const;

describe.each(["audience-smoke", "audience-stopped"])("%s", (name) => {
  const [trace, report] = raw(name), { crowd } = parseCrowd(trace, report);

  it("matches the published schema, is measured and used the frozen input", () => {
    expect(validate(trace), JSON.stringify(validate.errors)).toBe(true);
    expect(crowd.source).toBe("measured");
    const input = json("contracts", "manifests", "smoke.json");
    expect(crowd.actors.map((a) => [a.buyerId, a.plan, a.plannedMs])).toEqual(input.buyers.map((b: { buyerId: string; plan: string; arrivesMs: number }) => [b.buyerId, b.plan, b.arrivesMs]));
  });

  it("shows every buyer in exactly one group", () => {
    const shown = endings(crowd).flatMap((g) => g.actors.map((a) => a.buyerId));
    expect(shown.sort()).toEqual(crowd.actors.map((a) => a.buyerId).sort());
  });

  it.each<[string, (c: Crowd) => void]>([
    ["a missing buyer", (c) => { c.actors.pop(); }],
    ["a buyer who appears twice", (c) => { c.actors[1] = c.actors[0]!; }],
    ["a total that is off by one", (c) => { c.totals.outcomes.booked! += 1; }],
    ["a seat sold twice", (c) => { const [a, b] = c.actors.filter((x) => x.outcome === "booked"); a!.seatId = b!.seatId; }],
    ["an ending nobody knows", (c) => { c.actors[0]!.outcome = "surprise" as never; }],
    ["reordered time", (c) => { c.timeline.reverse(); }],
    ["interrupted buyers counted as gone", (c) => { c.timeline.at(-1)!.gone += 1; }],
    ["another run's check", (c) => { c.runId = "run_2222222222222222"; }],
  ])("refuses %s", (_, damage) => {
    const copy = structuredClone(crowd);
    damage(copy);
    expect(() => parseCrowd(copy, report)).toThrow(/damaged/);
  });
});

it("a stopped run cannot be shown as complete", () => {
  const [trace, report] = raw("audience-stopped");
  expect(() => parseCrowd(trace, { ...report, verdict: "ONE_WINNER" })).toThrow(/complete although it is not/);
});

it("says what is missing from an incomplete run", () => {
  const judged = parseCrowd(...raw("audience-stopped")), { crowd } = judged, words = verdictWords(judged);
  expect(words.title).toBe("Incomplete");
  for (const part of [`${crowd.totals.neverStarted} buyers never arrived`, `${crowd.totals.interrupted} were cut off`, `${crowd.stopped!.waiting} waiting`, `${crowd.stopped!.held} seat${crowd.stopped!.held === 1 ? "" : "s"} held`]) expect(words.text).toContain(part);
  expect(verdictWords(parseCrowd(...raw("audience-smoke"))).title).toBe("All 200 accounted for");
  const oversold = verdictWords({ ...judged, verdict: "OVERSOLD", checks: [{ id: "I1", label: "One owner per seat", ok: false, detail: "" }] });
  expect(oversold).toMatchObject({ tone: "end", title: "A seat was sold twice" });
});

it("draws steps, because a count holds until the next sample", () => {
  const t = (atMs: number, waiting: number) => ({ atMs, waiting, arrived: 0, shopping: 0, booked: 0, gone: 0 });
  expect(line([t(0, 0), t(50, 10), t(100, 5)], "waiting", 100, 10, 200, 100)).toBe("M0.0,100.0H100.0V0.0H200.0V50.0");
  expect(tickAt([t(0, 1), t(50, 2)], 49).waiting).toBe(1);
  expect(tickAt([t(0, 1), t(50, 2)], 50).waiting).toBe(2);
  expect(tally([])).toEqual({});
});
