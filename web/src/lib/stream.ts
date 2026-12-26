// What spectators see: a snapshot, then events. The same pure reducer is used
// live and for recordings. contracts/stream.schema.json is the published
// description, and everything that arrives is checked here at run time.
export const STATES = ["AVAILABLE", "HELD", "PAYMENT_PENDING", "CONFIRMED"] as const;
export type SeatState = (typeof STATES)[number];
export interface Seat { seatId: string; state: SeatState; version: number; holdId?: string; buyer?: string }
export interface SeatEvent {
  cursor: number; eventId: string; kind: string; seatId: string; buyer: string; from: SeatState; to: SeatState; version: number;
  holdId: string; causeId?: string; elapsedMs: number; decidedAt: string; visibleAt: string;
}
export interface Counts { available: number; held: number; paying: number; sold: number; claims: number }
/** Every seat exactly as of one cursor. */
export interface View { runId: string; cursor: number; startedAt: string; elapsedMs: number; seats: ReadonlyMap<string, Seat>; counts: Counts; digest?: string }
export type Message = { runId: string; cursor: number } & (
  { type: "hello" | "beat" } | { type: "events"; events: SeatEvent[] } | { type: "resync"; reason: string });

const counter = { AVAILABLE: "available", HELD: "held", PAYMENT_PENDING: "paying", CONFIRMED: "sold" } as const;
const moves: Record<string, readonly [SeatState, SeatState]> = {
  "seat.held": ["AVAILABLE", "HELD"], "hold.cancelled": ["HELD", "AVAILABLE"], "hold.expired": ["HELD", "AVAILABLE"],
  "checkout.started": ["HELD", "PAYMENT_PENDING"], "seat.confirmed": ["PAYMENT_PENDING", "CONFIRMED"],
  "payment.declined": ["PAYMENT_PENDING", "AVAILABLE"], "payment.expired": ["PAYMENT_PENDING", "AVAILABLE"],
};

export function need(ok: unknown, why: string): asserts ok {
  if (!ok) throw new Error(`The data makes no sense: ${why}.`);
}
const isCount = (n: unknown): n is number => Number.isSafeInteger(n) && (n as number) >= 0;
const isTime = (s: unknown): s is string => typeof s === "string" && !Number.isNaN(Date.parse(s));
const isId = (s: unknown, kind: string) => typeof s === "string" && new RegExp(`^${kind}_[a-z0-9]{16}$`).test(s);
const isSeat = (s: unknown): s is string => typeof s === "string" && /^[A-Y]-(0[1-9]|[1-3][0-9]|40)$/.test(s);

/** Cursors are 64 bits wide on the wire, so they travel as text. */
function cursorOf(raw: unknown): number {
  need(typeof raw === "string" && /^(0|[1-9]\d{0,17})$/.test(raw) && Number.isSafeInteger(Number(raw)), "a cursor is not a whole number");
  return Number(raw);
}

export function eventOf(raw: any): SeatEvent {
  const cursor = cursorOf(raw?.cursor), move = moves[raw.kind];
  need(move && move[0] === raw.from && move[1] === raw.to, `"${raw.kind}" does not lead from ${raw.from} to ${raw.to}`);
  need(isId(raw.eventId, "evt") && isId(raw.holdId, "hold") && isSeat(raw.seatId) && typeof raw.buyer === "string", "an event has no proper name");
  need(isCount(raw.version) && raw.version > 0 && isCount(raw.elapsedMs) && isTime(raw.decidedAt) && isTime(raw.visibleAt), "an event has no proper time or version");
  return { ...raw, cursor };
}

export function parseMessage(raw: any, runId: string): Message {
  need(raw?.schema === 1, "unknown format");
  need(raw.runId === runId, "it belongs to another run");
  const cursor = cursorOf(raw.cursor);
  switch (raw.type) {
    case "hello": case "beat": return { type: raw.type, runId, cursor };
    case "resync": need(typeof raw.reason === "string", "no reason to start over"); return { type: "resync", runId, cursor, reason: raw.reason };
    case "events": {
      need(Array.isArray(raw.events) && raw.events.length, "a message without events");
      const events = raw.events.map(eventOf) as SeatEvent[];
      need(events.at(-1)!.cursor === cursor && events.every((e, i) => i === 0 || e.cursor === events[i - 1]!.cursor + 1), "events are out of order");
      return { type: "events", runId, cursor, events };
    }
    default: throw new Error("The data makes no sense: unknown message.");
  }
}

export function recount(seats: Iterable<Seat>): Omit<Counts, "claims"> {
  const n = { available: 0, held: 0, paying: 0, sold: 0 };
  for (const s of seats) n[counter[s.state]]++;
  return n;
}
const sameCounts = (a: Omit<Counts, "claims">, b: Omit<Counts, "claims">) => (["available", "held", "paying", "sold"] as const).every((k) => a[k] === b[k]);

export function parseSnapshot(raw: any, runId: string): View {
  need(raw?.schema === 1, "unknown format");
  need(raw.runId === runId, "it belongs to another run");
  need(Array.isArray(raw.seats) && raw.seats.length && isTime(raw.startedAt) && isCount(raw.elapsedMs) && isCount(raw.counts?.claims), "the snapshot is incomplete");
  const seats = new Map<string, Seat>();
  for (const s of raw.seats as Seat[]) {
    need(isSeat(s.seatId) && STATES.includes(s.state) && isCount(s.version) && !seats.has(s.seatId), "a seat is damaged");
    need((s.state === "AVAILABLE") === !s.holdId && (s.state === "AVAILABLE") === !s.buyer, `nobody or two people have ${s.seatId}`);
    seats.set(s.seatId, s);
  }
  need(sameCounts(recount(seats.values()), raw.counts), "its counts are not what its seats add up to");
  return { runId, cursor: cursorOf(raw.cursor), startedAt: raw.startedAt, elapsedMs: raw.elapsedMs, seats, counts: raw.counts, digest: raw.digest };
}

export interface Applied { view: View; applied: SeatEvent[]; known: number; gap: boolean }

/** Applies events in order. One that is known already changes nothing. At a gap
 *  it stops: what comes after cannot be judged without what is missing. */
export function apply(view: View, events: readonly SeatEvent[]): Applied {
  const seats = new Map(view.seats), counts = { ...view.counts }, applied: SeatEvent[] = [];
  let { cursor, elapsedMs } = view, known = 0, gap = false;
  for (const e of events) {
    if (e.cursor <= cursor) { known++; continue; }
    if (e.cursor !== cursor + 1) { gap = true; break; }
    const seat = seats.get(e.seatId);
    need(seat && seat.version + 1 === e.version && seat.state === e.from, `${e.seatId} cannot go to version ${e.version}`);
    need(e.from === "AVAILABLE" || (seat.holdId === e.holdId && seat.buyer === e.buyer), `${e.seatId} belongs to somebody else`);
    seats.set(e.seatId, e.to === "AVAILABLE" ? { seatId: e.seatId, state: e.to, version: e.version } : { seatId: e.seatId, state: e.to, version: e.version, holdId: e.holdId, buyer: e.buyer });
    counts[counter[e.from]]--; counts[counter[e.to]]++;
    if (e.from === "AVAILABLE") counts.claims++;
    cursor = e.cursor; elapsedMs = Math.max(elapsedMs, e.elapsedMs);
    applied.push(e);
  }
  return { view: applied.length ? { runId: view.runId, startedAt: view.startedAt, cursor, elapsedMs, seats, counts } : view, applied, known, gap };
}

const inOrder = (seats: Iterable<Seat>) => [...seats].sort((a, b) => (a.seatId < b.seatId ? -1 : 1));

/** The same hash the service and the separate check make from their own data. */
export async function digest(seats: Iterable<Seat>): Promise<string> {
  const text = inOrder(seats).map((s) => `${s.seatId} ${s.state} ${s.version} ${s.holdId || "-"} ${s.buyer || "-"}\n`).join("");
  return [...new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text)))].map((b) => b.toString(16).padStart(2, "0")).join("");
}

/** Seats grouped by row, for drawing. */
export function rows(view: View): [string, Seat[]][] {
  const all = new Map<string, Seat[]>();
  for (const s of inOrder(view.seats.values())) all.set(s.seatId[0]!, [...(all.get(s.seatId[0]!) ?? []), s]);
  return [...all];
}

const happened = (events: readonly SeatEvent[], elapsedMs: number) => { // how many, by bisection
  let low = 0, n = events.length;
  while (low < n) { const mid = (low + n) >> 1; if (events[mid]!.elapsedMs <= elapsedMs) low = mid + 1; else n = mid; }
  return n;
};
/** When something changes after a moment. Backwards: right before the last change. */
export function nextMoment(events: readonly SeatEvent[], elapsedMs: number, forward: boolean): number | undefined {
  const n = happened(events, elapsedMs);
  return forward ? events[n]?.elapsedMs : n > 0 ? events[n - 1]!.elapsedMs - 1 : undefined;
}

/** The seats at a moment, in milliseconds since the run was created, rebuilt from the beginning. */
export const viewAt = (start: View, events: readonly SeatEvent[], elapsedMs: number): View => apply(start, events.filter((e) => e.elapsedMs <= elapsedMs)).view;

const EVERY = 250;
/** viewAt for somebody who moves through time: it goes on from the last moment,
 *  or from a kept one shortly before. The answers are the same. */
export function seeker(start: View, events: readonly SeatEvent[]): (elapsedMs: number) => View {
  const kept = [start];
  let last = start;
  const upTo = (from: View, n: number) => apply(from, events.slice(from.cursor - start.cursor, n)).view;
  return (elapsedMs) => {
    const n = happened(events, elapsedMs), done = last.cursor - start.cursor;
    if (done === n) return last;
    const mark = Math.floor(n / EVERY);
    while (kept.length <= mark) kept.push(upTo(kept.at(-1)!, kept.length * EVERY));
    return (last = upTo(done < n && last.cursor > kept[mark]!.cursor ? last : kept[mark]!, n));
  };
}
