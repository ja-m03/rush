import { readFileSync } from "node:fs";
import { join } from "node:path";
import Ajv from "ajv";
import addFormats from "ajv-formats";
import { describe, expect, it } from "vitest";
import { type Drill, drills, endOf, ends, faults, links, parseDrill, partNames, phases, seatAt, seatStates, STATES } from "../src/lib/drills";
import { followDrill, parseDrillStatus } from "../src/lib/live";

const root = join(import.meta.dirname, "..", "..");
const json = (...path: string[]) => JSON.parse(readFileSync(join(root, ...path), "utf8"));
const ajv = new Ajv({ allErrors: true });
addFormats(ajv);
const schema = json("contracts", "drill.schema.json"), validate = ajv.compile(schema);
const load = (name: string) => [json("evidence", "recordings", "drills", name, "trace.json"), json("evidence", "recordings", "drills", name, "report.json")] as const;

it("offers the six experiments of the contract, each explained", () => {
  expect(drills).toEqual(json("contracts", "drills.json").drills);
  expect(drills.map((d) => d.name).sort()).toEqual([...schema.properties.name.enum].sort());
  for (const d of drills) for (const text of [d.title, d.happens, d.trigger, d.expect, faults[d.fault]]) expect(text.length, d.name).toBeGreaterThan(8);
});

it("has words for every state, part and ending", () => {
  expect(Object.keys(seatStates)).toEqual(schema.properties.steps.items.properties.seat.enum);
  expect(Object.keys(partNames).sort()).toEqual([...schema.definitions.part.enum].sort());
  expect([...STATES].filter((s) => !(s in phases))).toEqual(["idle", "done", "failed"]);
  for (const x of [...Object.values(seatStates), ...Object.values(phases), ...Object.values(ends)]) expect(x.means).toMatch(/\.$/);
  expect(new Set(links.flat())).toEqual(new Set(Object.keys(partNames)));
});

describe.each(drills.map((d) => d.name))("%s", (name) => {
  const [trace, report] = load(name);
  const played = parseDrill(trace, report, name);

  it("is a measured record that matches the published schema", () => {
    expect(validate(trace), JSON.stringify(validate.errors)).toBe(true);
    expect(trace.source).toBe("measured");
    expect(endOf(played)).toBe("kept");
  });
  it("shows its fault or its rush, and ends with a sold seat", () => {
    expect(played.drill.steps.some((s) => s.mark === "fault")).toBe(true);
    expect(seatAt(played.drill, 0)).toBe("AVAILABLE");
    expect(seatAt(played.drill, played.drill.steps.length)).toBe("CONFIRMED");
  });
  it("lights only who took part", () => {
    const lit = played.drill.parts.filter((p) => p.count > 0).map((p) => p.id);
    const acting = new Set(played.drill.steps.map((s) => s.by));
    for (const p of acting) expect(lit).toContain(p);
    // The booking service may take part by nothing but answering.
    expect(lit.filter((p) => !acting.has(p) && p !== "api")).toEqual([]);
    expect(lit.includes("harness")).toBe(name === "worker-restart");
    expect(lit.includes("spectator")).toBe(name === "spectator");
    expect(lit).not.toContain("cache");
  });
  it.each<[string, (d: Drill) => void]>([
    ["a removed step", (d) => d.steps.splice(2, 1)],
    ["reordered time", (d) => { d.steps[1]!.atMs = 1e9; }],
    ["another run's check", (d) => { d.runId = "run_2222222222222222"; }],
    ["another experiment", (d) => { d.name = d.name === "rivals" ? "spectator" : "rivals"; }],
    ["no promises", (d) => { d.promises = []; }],
    ["a program that acts but took no part", (d) => { d.parts.find((p) => p.id === "database")!.count = 0; }],
    ["a missing program", (d) => { d.parts.pop(); }],
  ])("refuses %s", (_, damage) => {
    const copy = structuredClone(trace);
    damage(copy);
    expect(() => parseDrill(copy, report, name)).toThrow(/damaged/);
  });
});

it("calls nothing a success without every promise and the separate check", () => {
  const [trace, report] = load("lost-reply");
  const end = (change: (t: any, r: any) => void) => { const t = structuredClone(trace), r = structuredClone(report); change(t, r); return endOf(parseDrill(t, r, "lost-reply")); };
  expect(end((t) => { t.promises[1].ok = false; })).toBe("broken");
  expect(end((_, r) => { r.verdict = "INCOMPLETE"; })).toBe("unchecked");
  expect(end((t) => { t.stopped = "asked"; t.promises = []; })).toBe("asked");
  expect(end((t) => { t.stopped = "time"; t.promises = []; })).toBe("time");
});

it("understands the service's news and refuses anything else", () => {
  const news = { service: "svc_1", seq: 3, state: "running", name: "rivals", missing: {} };
  expect(parseDrillStatus(news)).toEqual(news);
  for (const bad of [{ ...news, state: "exploding" }, { ...news, seq: "3" }, { ...news, missing: undefined }, null]) expect(() => parseDrillStatus(bad)).toThrow("unknown way");
  expect(typeof followDrill).toBe("function");
});
