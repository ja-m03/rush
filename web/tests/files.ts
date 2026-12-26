// Recordings as they lie in the project, for tests.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import Ajv from "ajv";
import addFormats from "ajv-formats";
import { type Index, Timeline } from "../src/lib/recording";
import type { SeatEvent, View } from "../src/lib/stream";

export const root = join(import.meta.dirname, "..", "..");
export const json = (...path: string[]) => JSON.parse(readFileSync(join(root, ...path), "utf8"));
export const recorded = (name: string, path: string) => json("evidence", "recordings", ...name.split("/"), ...path.split("/"));

/** Checks against a published schema. Some refer to each other. */
export function schema(name: string) {
  const ajv = new Ajv({ allErrors: true });
  addFormats(ajv);
  for (const other of ["stream", "seat-evidence", "recording"]) if (other !== name) ajv.addSchema(json("contracts", `${other}.schema.json`));
  return ajv.compile(json("contracts", `${name}.schema.json`));
}
export function timelineOf(name: string, read = (path: string): unknown => recorded(name, path)) {
  const index = recorded(name, "recording.json") as Index;
  return new Timeline(index, async (path) => read(path));
}
/** All changes of a recording, and the seats before the first of them. */
export async function whole(t: Timeline): Promise<{ start: View; events: SeatEvent[] }> {
  const parts = await Promise.all(Array.from({ length: t.parts }, (_, i) => t.load(i)));
  return { start: parts[0]!.start, events: parts.flatMap((p) => p.events) };
}
