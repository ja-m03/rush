// The story of one seat: its changes from the event stream, and what the
// service wrote down beside them. contracts/seat-evidence.schema.json describes
// the recorded form. Everything that arrives is checked here at run time.
import type { Seat, SeatEvent, SeatState, View } from "./stream";

export interface Change { eventId: string; kind: string; version: number; buyer: string; holdId: string; at: number; causeId?: string; elapsedMs?: number }
export interface Receipt { orderId: string; buyerId: string; issuedAt: string }
export interface Hold { holdId: string; buyerId: string; state: string; createdAt: string; expiresAt: string; paymentDeadline?: string; closedAt?: string; orderId?: string }
export interface Payment { operationKey: string; kind: "authorize" | "capture" | "void"; holdId: string; deliveries: number; status: string; authorizationId?: string; effectId?: string; answeredAt?: string }
export interface Attempt { commandId: string; operation: "hold" | "cancel" | "checkout"; buyerId: string; status: number; code?: string; holdId?: string; seatVersion: number; decidedAt: string; rowWaitUs: number; requestId?: string; replays: number; repeatedAt?: string }
export interface Evidence { receipts: readonly Receipt[]; holds: readonly Hold[]; payments: readonly Payment[]; attempts: readonly Attempt[] }

function need(ok: unknown, why: string): asserts ok {
  if (!ok) throw new Error(`The evidence for this seat makes no sense: ${why}.`);
}
const isTime = (s: unknown) => typeof s === "string" && !Number.isNaN(Date.parse(s));
const maybeTime = (s: unknown) => s === undefined || isTime(s);
const alias = (buyerId: string) => buyerId.replace(/^buyer-/, "");

export const changeOf = (e: SeatEvent): Change => ({ eventId: e.eventId, kind: e.kind, version: e.version, buyer: e.buyer, holdId: e.holdId, at: Date.parse(e.decidedAt), causeId: e.causeId, elapsedMs: e.elapsedMs });

export function parseEvidence(raw: any): Evidence {
  need([raw?.receipts, raw?.holds, raw?.payments, raw?.attempts].every(Array.isArray), "a part is missing");
  need(raw.receipts.every((r: Receipt) => r.orderId && r.buyerId && isTime(r.issuedAt)), "a receipt is damaged");
  need(raw.holds.every((h: Hold) => h.holdId && h.buyerId && isTime(h.createdAt) && isTime(h.expiresAt) && maybeTime(h.paymentDeadline) && maybeTime(h.closedAt)), "a hold is damaged");
  need(raw.payments.every((p: Payment) => p.operationKey && p.holdId && Number.isSafeInteger(p.deliveries) && maybeTime(p.answeredAt)), "a payment is damaged");
  need(raw.attempts.every((a: Attempt) => a.commandId && a.buyerId && Number.isSafeInteger(a.status) && Number.isSafeInteger(a.replays) && isTime(a.decidedAt) && maybeTime(a.repeatedAt)), "a request is damaged");
  return { receipts: raw.receipts, holds: raw.holds, payments: raw.payments, attempts: raw.attempts };
}

export function groupBy<T>(all: readonly T[], key: (x: T) => string): Map<string, T[]> {
  const groups = new Map<string, T[]>();
  for (const x of all) { const k = key(x), g = groups.get(k); if (g) g.push(x); else groups.set(k, [x]); }
  return groups;
}

/** What GET /v1/runs/{run}/seats/{seat}/history answers. */
export function parseHistory(raw: any, seatId: string): { changes: Change[]; evidence: Evidence; truncated: boolean } {
  need(raw?.seatId === seatId && Array.isArray(raw.events), "it is about another seat");
  const changes = raw.events.map((e: any) => ({ eventId: e.eventId, kind: e.kind, version: e.seatVersion, buyer: alias(e.buyerId), holdId: e.holdId, at: Date.parse(e.occurredAt), causeId: e.commandId ?? e.operationKey })) as Change[];
  const evidence = parseEvidence(raw), truncated = raw.truncated === true;
  if (!truncated) agree(changes, evidence);
  return { changes, evidence, truncated };
}

/** One row of a recorded run. */
export function parseRow(raw: any, runId: string, row: string): ReadonlyMap<string, Evidence> {
  need(raw?.schema === 1 && raw.kind === "rush.seats" && raw.runId === runId && raw.row === row, "it is from another run or row");
  return new Map(Object.entries(raw.seats ?? {}).map(([id, e]) => [id, parseEvidence(e)]));
}

/** The changes and the evidence come from different tables. They have to tell the same story. */
export function agree(changes: readonly Change[], e: Evidence) {
  need(changes.every((c, i) => c.version === i + 1), "a change is missing");
  const claims = changes.filter((c) => c.kind === "seat.held");
  need(claims.length === e.holds.length && claims.every((c) => e.holds.some((h) => h.holdId === c.holdId && alias(h.buyerId) === c.buyer)), "a claim has no hold");
  const sales = changes.filter((c) => c.kind === "seat.confirmed");
  need(sales.every((c) => e.receipts.some((r) => r.orderId === e.holds.find((h) => h.holdId === c.holdId)?.orderId)), "a sale has no receipt");
  need(e.receipts.length >= sales.length, "a receipt is missing");
}

export type Names = ReadonlyMap<string, string>;
/** Many simulated buyers share a first name, so the number stays with it. */
export const who = (buyer: string, names: Names) => (names.has(buyer) ? `${names.get(buyer)} (${buyer})` : `buyer ${buyer}`);

export interface Entry { key: string; at: number; tone: "good" | "bad" | "open" | "plain"; text: string; detail?: string; version?: number; elapsedMs?: number; codes: [string, string][] }

/** Where playback has to go to show an entry, on the clock of the crowd. The map
 *  follows the log, whose time is rounded and never runs backwards, so it can
 *  show a change a little after it was decided. */
export const momentOf = (e: Pick<Entry, "at" | "elapsedMs">, start: number, offset: number) => Math.max(0, e.at - start, (e.elapsedMs ?? 0) - offset);

const said: Record<string, [Entry["tone"], (name: string) => string]> = {
  "seat.held": ["open", (n) => `Held for ${n}`], "checkout.started": ["open", (n) => `${n} starts to pay`], "seat.confirmed": ["good", (n) => `Payment approved. Sold to ${n}`],
  "hold.cancelled": ["plain", (n) => `${n} gives it back. Free again`], "hold.expired": ["plain", (n) => `${n} ran out of time. Free again`],
  "payment.declined": ["bad", (n) => `Payment of ${n} declined. Free again`], "payment.expired": ["bad", (n) => `The payment of ${n} took too long. Free again`],
};
const times = (n: number) => (n === 1 ? "once" : `${n} times`);

/** Everything that had happened to a seat by a moment, in order. clock turns a time into words. */
export function entries(changes: readonly Change[], e: Evidence | undefined, until: number, names: Names, clock: (at: number) => string): Entry[] {
  const all: Entry[] = changes.filter((c) => c.at <= until).map((c) => {
    const [tone, text] = said[c.kind] ?? ["plain", () => c.kind], hold = e?.holds.find((h) => h.holdId === c.holdId);
    const cause = e?.attempts.find((a) => a.commandId === c.causeId), paid = e?.payments.find((p) => p.operationKey === c.causeId);
    const detail = !hold ? undefined : c.kind === "seat.held" ? `Has to start paying before ${clock(Date.parse(hold.expiresAt))}`
      : c.kind === "checkout.started" && hold.paymentDeadline ? `The payment has to be approved before ${clock(Date.parse(hold.paymentDeadline))}` : undefined;
    const codes: Entry["codes"] = [["Hold", c.holdId], ["Change", c.eventId]];
    if (cause?.requestId) codes.push(["Request", cause.requestId]);
    if (c.causeId) codes.push([cause ? "Command" : "Caused by", c.causeId]);
    if (c.kind === "seat.confirmed" && hold?.orderId) codes.unshift(["Order", hold.orderId]);
    if (paid?.authorizationId) codes.push(["Authorization", paid.authorizationId]);
    return { key: c.eventId, at: c.at, tone, text: text(who(c.buyer, names)), detail, version: c.version, elapsedMs: c.elapsedMs, codes };
  });
  for (const p of e?.payments ?? []) {
    const at = Date.parse(p.answeredAt ?? "");
    if (!(at <= until) || p.kind === "authorize") continue; // an approval is the change above
    all.push({ key: p.operationKey, at, tone: "plain", text: { captured: "Payment collected", voided: "Late approval cancelled, nothing was charged" }[p.status] ?? `The provider answered "${p.status}"`,
      detail: p.deliveries > 1 ? `Asked ${times(p.deliveries)} with the same key, so it counts once` : undefined, codes: [["Provider's record", p.effectId || "none"], ["Key", p.operationKey]] });
  }
  for (const a of e?.attempts ?? []) {
    const at = Date.parse(a.repeatedAt ?? "");
    if (at <= until) all.push({ key: `${a.commandId}+`, at, tone: "plain", text: `${who(alias(a.buyerId), names)} asked again`, detail: `Repeated ${times(a.replays)} with the same key, and got the first answer again`, codes: [["Command", a.commandId]] });
  }
  return all.sort((x, y) => x.at - y.at || (x.version ?? Infinity) - (y.version ?? Infinity));
}

/** Requests for the seat that were turned down by a moment. */
export const refusals = (e: Evidence, until: number) => e.attempts.filter((a) => a.status >= 400 && Date.parse(a.decidedAt) <= until);

/** Whether something about this seat is still on its way that no seat change will announce. */
export const unsettled = (e: Evidence) => e.receipts.length > 0 && !e.payments.some((p) => p.kind === "capture" && p.status === "captured");

export type Look = "off" | "available" | "held" | "paying" | "sold" | "disputed";
const looks: Record<SeatState, Look> = { AVAILABLE: "available", HELD: "held", PAYMENT_PENDING: "paying", CONFIRMED: "sold" };
export const lookOf = (seat: Seat | undefined, twice?: boolean): Look => (!seat ? "off" : twice ? "disputed" : looks[seat.state]);
export const lookWord: Record<Look, string> = { off: "Not on sale", available: "Free", held: "Held", paying: "Paying", sold: "Sold", disputed: "Sold twice" };

/** How the sale stands. Held seats and open payments may come back, so only
 *  confirmed sales of every seat are "sold out". */
export function standing({ counts: c, seats }: View): { state: "untouched" | "open" | "none_free" | "sold_out"; title: string; text: string } {
  const back = c.held + c.paying, n = (x: number) => x.toLocaleString("en");
  if (c.sold === seats.size) return { state: "sold_out", title: "Sold out", text: `All ${n(c.sold)} seats are paid for.` };
  if (c.available === 0) return { state: "none_free", title: "No free seat right now", text: `${n(back)} of them ${back === 1 ? "is" : "are"} not paid for yet and may come back.` };
  if (c.claims === 0) return { state: "untouched", title: "Nobody has a seat yet", text: `${n(seats.size)} seats are on sale.` };
  return { state: "open", title: `${n(c.available)} ${c.available === 1 ? "seat" : "seats"} free`, text: `${n(c.sold)} of ${n(seats.size)} are paid for.` };
}

export type Found = { rows: string[]; seats: string[] };
/** What a visitor means by "c7", "C-07", "row c", "Goran" or "0096". */
export function find(query: string, view: View, names: Names): Found {
  const q = query.trim().toLowerCase(), m = /^(?:row\s*)?([a-y])(?:\s*-?\s*0*(\d{1,2}))?$/.exec(q);
  if (!q) return { rows: [], seats: [] };
  if (m) {
    const row = m[1]!.toUpperCase();
    if (!m[2]) return { rows: [row], seats: [] };
    const n = Number(m[2]);
    return { rows: [], seats: n >= 1 && n <= 40 ? [`${row}-${String(n).padStart(2, "0")}`] : [] };
  }
  const seats = [...view.seats.values()].filter((s) => s.buyer && (s.buyer === q || (names.get(s.buyer) ?? "").toLowerCase().startsWith(q) || who(s.buyer, names).toLowerCase() === q));
  return { rows: [], seats: seats.map((s) => s.seatId).sort() };
}
