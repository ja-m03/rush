import { readFileSync } from "node:fs";
import { join } from "node:path";
import Ajv from "ajv";
import addFormats from "ajv-formats";
import { expect, it } from "vitest";
import { label, parseRecovery, type Recovery } from "../src/lib/recovery";

const root = join(import.meta.dirname, "..", "..");
const json = (...path: string[]) => JSON.parse(readFileSync(join(root, ...path), "utf8"));
const ajv = new Ajv({ allErrors: true, allowUnionTypes: true });
addFormats(ajv);
const recorded = parseRecovery(json("evidence", "recovery", "recovery.json"));

it("matches the published schema and is measured", () => {
  const validate = ajv.compile(json("contracts", "recovery.schema.json"));
  expect(validate(recorded), JSON.stringify(validate.errors)).toBe(true);
  expect(recorded.source).toBe("measured");
});

it("never gives a real crash the name of a fault made on purpose", () => {
  expect(new Set(Object.values(label)).size).toBe(4);
  for (const c of recorded.cases) expect(c.killedProcess !== undefined, c.title).toBe(c.how === "process_killed");
  for (const [how, text] of Object.entries(recorded.means)) expect(/crash\. /.test(text), how).toBe(how === "process_killed");
});

it.each<[string, (r: Recovery) => void]>([
  ["a missing fault", (r) => { r.cases[0]!.timeline = r.cases[0]!.timeline.filter((m) => m.mark !== "process_killed"); }],
  ["an unknown kind of fault", (r) => { r.cases[0]!.how = "bad luck" as never; }],
  ["a sale that never finished", (r) => { r.cases[0]!.after.unfinishedJobs = 1; }],
  ["another order at the end", (r) => { r.cases[0]!.after.orderId = "ord_2222222222222222"; }],
  ["a failed check", (r) => { r.cases[0]!.verdict = "INCOMPLETE" as never; }],
  ["reordered time", (r) => { r.cases[0]!.timeline[1]!.atMs = 1e9; }],
  ["no stories", (r) => { r.cases = []; }],
])("refuses %s", (_, damage) => {
  const copy = structuredClone(recorded);
  damage(copy);
  expect(() => parseRecovery(copy)).toThrow(/damaged/);
});
