import { readFileSync } from "node:fs";
import { join } from "node:path";
import Ajv from "ajv";
import addFormats from "ajv-formats";
import { describe, expect, it } from "vitest";
import { frameAt, frames } from "../src/lib/playback";
import { parseRun, type Trace } from "../src/lib/trace";
import { raceLength, story } from "../src/lib/words";

const root = join(import.meta.dirname, "..", "..");
const json = (...path: string[]) => JSON.parse(readFileSync(join(root, ...path), "utf8"));
const ajv = new Ajv({ allErrors: true });
addFormats(ajv);
const validate = ajv.compile(json("contracts", "trace.schema.json"));
const load = (name: string) => parseRun(json("evidence", "recordings", name, "trace.json"), json("evidence", "recordings", name, "report.json"));

describe.each(["duel-baseline", "duel-protected"])("%s", (name) => {
  const { trace, report } = load(name);

  it("matches the published schema and is measured", () => {
    expect(validate(trace), JSON.stringify(validate.errors)).toBe(true);
    expect(trace.source).toBe("measured");
  });

  it("seeking to any step equals playing up to it", () => {
    const played = frames(trace);
    expect(played).toHaveLength(trace.steps.length + 1);
    for (let n = 0; n <= trace.steps.length; n++) expect(frameAt(trace, n)).toEqual(played[n]);
  });

  it("ends where the separate check says it ended", () => {
    const end = frameAt(trace, trace.steps.length);
    expect(end.finished).toBe(true);
    expect(end.promises).toHaveLength(report.distinctRefs);
    expect([...end.promises].sort()).toEqual(trace.issued.map((i) => i.ref).sort());
  });

  it("uses the same frozen inputs", () => {
    expect(trace.manifest.sha256).toBe(load("duel-baseline").trace.manifest.sha256);
  });

  it.each<[string, (t: Trace) => void]>([
    ["a removed step", (t) => t.steps.splice(3, 1)],
    ["a cut-off ending", (t) => t.steps.pop()],
    ["a missing reply", (t) => t.replies.pop()],
    ["reordered time", (t) => { t.steps[2]!.atUs = 1e9; }],
    ["an unknown step", (t) => { t.steps[1]!.kind = "surprise" as never; }],
    ["another run's check", (t) => { t.runId = "run_2222222222222222"; }],
    ["a run that stopped at a hold", (t) => { t.stage = "hold" as never; }],
  ])("refuses %s", (_, damage) => {
    const copy = structuredClone(trace);
    damage(copy);
    expect(() => parseRun(copy, report)).toThrow(/damaged/);
  });
});

it("tells the two endings apart", () => {
  const unsafe = load("duel-baseline").trace, safe = load("duel-protected").trace;
  const end = (t: Trace) => frameAt(t, t.steps.length);
  expect(end(unsafe).seat).toBe("disputed");
  expect(end(safe).seat).toBe("confirmed");
  expect(story(unsafe, end(unsafe)).headline).toBe("One seat. Two confirmations.");
  expect(story(safe, end(safe)).headline).toBe("One seat. One order.");
  expect(raceLength(unsafe)).toBeGreaterThan(0);
  const checkout = safe.steps.find((s) => s.kind === "checkout.sent")!;
  expect(raceLength(safe), "paying is not part of the race").toBeLessThan(checkout.atUs);
});

it("does not call a hold or a started payment a sale", () => {
  const { trace } = load("duel-protected");
  const looks = frames(trace).map((f) => f.seat).filter((look, i, all) => look !== all[i - 1]);
  expect(looks).toEqual(["available", "held", "pending", "confirmed"]);
  const sale = trace.steps.findIndex((s) => s.kind === "seat.confirmed");
  expect(frameAt(trace, sale).promises).toEqual([]);
  expect(frameAt(trace, sale + 1).promises).toEqual([trace.final.ref]);
});
