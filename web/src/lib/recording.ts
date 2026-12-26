// Opens recordings. Every file is compared with the size and digest in its
// recording's index, and the index with the digest this page was built with, so
// a cut-off or changed file is noticed before anything of it is shown.
// contracts/recording.schema.json is the published description.
import generated from "../generated/catalog.json";
import { groupBy, parseRow, changeOf, agree, type Evidence } from "./evidence";
import { apply, type Counts, digest, eventOf, need as fits, nextMoment, parseSnapshot, type SeatEvent, seeker, type View } from "./stream";

export type Scene = "duel" | "line" | "crowd" | "drill";
export interface Card {
  name: string; scene: Scene; sha256: string; bytes: number; runId: string; recordedAt: string; revision: string; verdict: string;
  /** Of a crowd. */
  planned?: number; seats?: number; complete?: boolean;
}
export interface Index {
  schema: 1; kind: "rush.recording"; name: string; scene: Scene; source: "measured" | "fixture"; runId: string; event: string; venue: string; revision: string; recordedAt: string;
  manifest: { id: string; sha256: string; seed: number }; expected: string; verdict: string; verifiedAt: string;
  stream?: { startedAt: string; elapsedMs: number; cursor: string; seats: number; counts: Counts; digest: string; chunks: Chunk[] };
  files: { path: string; bytes: number; sha256: string }[];
}
export interface Chunk { path: string; after: string; through: string; fromMs: number; digest: string }
export interface Row { changes: ReadonlyMap<string, SeatEvent[]>; evidence: ReadonlyMap<string, Evidence>; stored: ReadonlyMap<string, object> }

export const catalog = generated.recordings as Card[];
export const card = (name: string) => catalog.find((c) => c.name === name);
/** The largest crowd in this copy of the page in which everybody was accounted for. */
export const largest = catalog.filter((c) => c.scene === "crowd" && c.complete).sort((a, b) => b.planned! - a.planned!)[0];
export const at = (name: string, path: string) => `${process.env.NEXT_PUBLIC_BASE_PATH ?? ""}/recordings/${name}/${path}`;

/** Something of a recording is missing or was changed. It says what. */
export class Incomplete extends Error {
  constructor(what: string) { super(`Incomplete evidence. ${what}`); }
}
/** Without a secure connection a browser has no way to compute digests. */
export const canHash = () => typeof crypto !== "undefined" && !!crypto.subtle;
const hex = (raw: ArrayBuffer) => [...new Uint8Array(raw)].map((b) => b.toString(16).padStart(2, "0")).join("");
const n = (x: number) => x.toLocaleString("en");

async function get(name: string, path: string, bytes: number, sha256: string): Promise<unknown> {
  let raw: ArrayBuffer;
  try {
    const r = await fetch(at(name, path));
    if (!r.ok) throw new Error(String(r.status));
    raw = await r.arrayBuffer();
  } catch { throw new Incomplete(`${path} of ${name} is missing from this copy of the site.`); }
  if (raw.byteLength !== bytes) throw new Incomplete(`${path} of ${name} has ${n(raw.byteLength)} bytes and should have ${n(bytes)}.`);
  if (canHash() && hex(await crypto.subtle.digest("SHA-256", raw)) !== sha256) throw new Incomplete(`${path} of ${name} was changed after it was recorded.`);
  if (!path.endsWith(".json")) return new TextDecoder().decode(raw);
  try { return JSON.parse(new TextDecoder().decode(raw)); } catch { throw new Incomplete(`${path} of ${name} cannot be read.`); }
}

/** Remembers what worked. What failed is asked for again. */
function once<T>(kept: Map<string, Promise<T>>, key: string, make: () => Promise<T>): Promise<T> {
  let p = kept.get(key);
  if (!p) kept.set(key, (p = make().catch((e) => { kept.delete(key); throw e; })));
  return p;
}

export interface Recording {
  index: Index;
  file: (path: string) => Promise<unknown>;
  timeline?: Timeline;
  row: (row: string) => Promise<Row>;
}

const opened = new Map<string, Promise<Recording>>();
export const open = (name: string) => once(opened, name, async () => {
  const c = card(name);
  if (!c) throw new Incomplete(`This copy of the site has no recording called ${name}.`);
  const index = (await get(name, "recording.json", c.bytes, c.sha256)) as Index;
  if (index.schema !== 1 || index.kind !== "rush.recording" || index.name !== name || index.runId !== c.runId) throw new Incomplete(`recording.json of ${name} is about something else.`);
  const files = new Map<string, Promise<unknown>>(), rows = new Map<string, Promise<Row>>();
  const file = (path: string) => once(files, path, () => {
    const f = index.files.find((x) => x.path === path);
    return f ? get(name, path, f.bytes, f.sha256) : Promise.reject(new Incomplete(`${name} never had ${path}.`));
  });
  return { index, file, timeline: index.stream && new Timeline(index, file), row: (row) => once(rows, row, async () => rowOf(await file(`seats/${row}.json`), index.runId, row)) };
});
/** The account of a run and its separate check, which every recording has. */
export async function account(name: string) {
  const r = await open(name), [trace, report] = await Promise.all([r.file("trace.json"), r.file("report.json")]);
  return { recording: r, trace, report };
}

function rowOf(raw: any, runId: string, row: string): Row {
  const evidence = parseRow(raw, runId, row);
  return { evidence, stored: new Map(Object.entries<object>(raw.seats)), changes: new Map(Object.entries<any>(raw.seats).map(([id, s]) => [id, (s.changes as unknown[]).map(eventOf)])) };
}

export interface Part { start: View; end: View; events: SeatEvent[]; seek: (elapsedMs: number) => View }

/** One part has to begin where the one before ended, and end where the index says. */
export async function parsePart(raw: any, index: Pick<Index, "runId" | "stream">, i: number): Promise<Part> {
  const chunk = index.stream!.chunks[i]!, before = index.stream!.chunks[i - 1];
  fits(raw?.schema === 1 && raw.kind === "rush.chunk" && raw.runId === index.runId, "this part belongs to another run");
  const start = parseSnapshot(raw.start, index.runId), events = (raw.events as unknown[]).map(eventOf);
  fits(String(start.cursor) === chunk.after && start.startedAt === index.stream!.startedAt, "this part does not begin where the one before ended");
  const { view: end, gap, applied } = apply(start, events);
  fits(!gap && applied.length === events.length && String(end.cursor) === chunk.through, "changes are missing");
  if (canHash()) {
    const [first, last] = await Promise.all([digest(start.seats.values()), digest(end.seats.values())]);
    fits(before ? first === before.digest : [...start.seats.values()].every((s) => s.state === "AVAILABLE" && s.version === 0), "the seats at the start of this part are not those of the part before");
    fits(last === chunk.digest, "the seats at the end of this part are different from what was recorded");
  }
  return { start, end, events, seek: seeker(start, events) };
}

/** The changes of a run, loaded part by part. Each part starts with every seat
 *  as it was, so no other part is needed to show a moment. */
export class Timeline {
  readonly elapsedMs: number;
  readonly total: number;
  readonly startedAt: number;
  private done = new Map<number, Part | Error>();
  private busy = new Map<string, Promise<Part>>();
  constructor(readonly index: Index, private file: (path: string) => Promise<unknown>) {
    this.elapsedMs = index.stream!.elapsedMs;
    this.total = Number(index.stream!.cursor);
    this.startedAt = Date.parse(index.stream!.startedAt);
  }
  get parts() { return this.index.stream!.chunks.length; }
  /** Which part has the seats at this moment. */
  partAt(elapsedMs: number) { return Math.max(0, this.index.stream!.chunks.findLastIndex((c) => c.fromMs <= elapsedMs)); }
  peek(i: number) { return this.done.get(i); }
  load(i: number): Promise<Part> {
    return once(this.busy, String(i), async () => {
      try {
        const part = await parsePart(await this.file(this.index.stream!.chunks[i]!.path), this.index, i);
        this.done.set(i, part);
        return part;
      } catch (e) { this.done.set(i, e as Error); throw e; }
    });
  }
  /** The seats at a moment, from the nearest part before it. */
  async at(elapsedMs: number) { return (await this.load(this.partAt(elapsedMs))).seek(elapsedMs); }
  /** The moment of the next change, or just before the last one. */
  beside(elapsedMs: number, forward: boolean): number | undefined {
    const i = this.partAt(elapsedMs), part = this.peek(i);
    if (!part || part instanceof Error) return undefined;
    return nextMoment(part.events, elapsedMs, forward) ?? (forward ? this.index.stream!.chunks[i + 1]?.fromMs : undefined);
  }
}

/** Reads a whole recording again and plays it from nothing, in the visitor's
 *  browser. Says what was compared, or throws at the first contradiction. */
export async function examine(name: string, parse: (scene: Scene, trace: unknown, report: unknown) => string): Promise<string[]> {
  const { recording: { index, file, timeline, row }, trace, report } = await account(name);
  const found: string[] = [];
  for (const f of index.files) await file(f.path);
  found.push(`${index.files.length} files, ${n(index.files.reduce((sum, f) => sum + f.bytes, 0))} bytes${canHash() ? " match their digests" : " have the right size. Digests need a secure connection"}`);
  found.push(parse(index.scene, trace, report));
  if (timeline) {
    const all: SeatEvent[] = [];
    let end: View | undefined;
    for (let i = 0; i < timeline.parts; i++) {
      const part = await timeline.load(i);
      end = apply(end ?? part.start, part.events).view; // goes on from its own seats, not from the part's
      all.push(...part.events);
    }
    fits(end!.cursor === timeline.total && (!canHash() || (await digest(end!.seats.values())) === index.stream!.digest), "it ends with other seats than were booked");
    found.push(`${n(timeline.total)} changes played from the first one end with the seats the database had`);
    const bySeat = groupBy(all, (e) => e.seatId), orders = new Map<string, string>();
    let seats = 0;
    for (const f of index.files.filter((x) => x.path.startsWith("seats/"))) {
      const { changes, evidence } = await row(f.path.slice(6, 7));
      for (const [id, e] of evidence) {
        const mine = changes.get(id) ?? [];
        fits(JSON.stringify(mine) === JSON.stringify(bySeat.get(id) ?? []), `the changes of ${id} are not those of the stream`);
        agree(mine.map(changeOf), e);
        for (const r of e.receipts) orders.set(r.orderId, `${id} ${r.buyerId}`);
        seats++;
      }
    }
    const buyers = ((trace as { actors?: { orderId?: string; seatId?: string; buyerId: string }[] }).actors ?? []).filter((a) => a.orderId);
    fits(buyers.every((a) => orders.get(a.orderId!) === `${a.seatId} ${a.buyerId}`), "a buyer holds an order that the seat does not know");
    fits(orders.size === (report as { distinctRefs: number }).distinctRefs, "the check counted other orders");
    found.push(`${n(seats)} seats and ${n(orders.size)} orders tell the same story as their holds, payments and buyers`);
  }
  return found;
}
