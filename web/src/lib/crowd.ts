// The journal of a simulated crowd, checked at run time.
// contracts/audience.schema.json is the published description.
export interface Tick { atMs: number; arrived: number; waiting: number; shopping: number; booked: number; gone: number }
export interface Actor {
  buyerId: string; name: string; plan: "buy" | "browse" | "reconsider" | "forget"; outcome: Outcome;
  plannedMs: number; startedMs?: number; endedMs?: number; ticket?: number; seatId?: string; orderId?: string;
}
export interface Latency { request: string; answer: "ok" | "refused" | "busy" | "unavailable" | "none"; count: number; p50Ms: number; p95Ms: number; p99Ms: number; maxMs: number; queuedP95Ms: number }
export interface Stopped { reason: "stopped" | "deadline"; atMs: number; neverStarted: number; interrupted: number; waiting: number; shopping: number; held: number; paying: number; givenBack: number }
export interface Crowd {
  schema: 1; kind: "rush.audience"; source: "measured" | "fixture"; runId: string; recordedAt: string; revision: string;
  manifest: { id: string; sha256: string; seed: number }; capacity: number;
  limits: { shopping: number; waiting: number; actors: number; connections: number; arrivalsMs: number; deadlineMs: number };
  elapsedMs: number; stopped?: Stopped;
  totals: { planned: number; started: number; dropped: number; neverStarted: number; finished: number; interrupted: number; outcomes: Partial<Record<Outcome, number>> };
  traffic: { requests: number; retries: number; lostReplies: number; called: number; peakInFlight: number; peakActors: number; connectionsOpened: number; requestsPerSecond: number; latestStartMs: number };
  latency: Latency[]; timeline: Tick[]; actors: Actor[];
}
export interface Check { id: string; label: string; ok: boolean; detail: string }
export interface Judged { crowd: Crowd; verdict: "ONE_WINNER" | "INCOMPLETE" | "OVERSOLD" | "ERROR"; checks: Check[]; conflictingRefs: readonly string[] }

/** In the order they are shown. The last four mean that part of the plan did not happen. */
export const OUTCOMES = {
  booked: "Got a seat",
  seats_gone: "Every seat they wanted was taken",
  sold_out: "Came after the last seat",
  browsed: "Only looked",
  gave_up: "Lost patience in the line",
  turned_away: "The line stayed full",
  turn_ran_out: "Let their turn pass",
  hold_ran_out: "Came back to pay too late",
  declined: "Payment declined",
  payment_ran_out: "The payment took too long",
  failed: "Got an answer that makes no sense",
  interrupted: "Cut off by the stop",
  never_started: "Never arrived",
  dropped: "Not sent, the generator was full",
} as const;
export type Outcome = keyof typeof OUTCOMES;
const UNFINISHED: readonly Outcome[] = ["failed", "interrupted", "never_started", "dropped"];
export const isUnfinished = (o: Outcome) => UNFINISHED.includes(o);

function need(ok: unknown, why: string): asserts ok {
  if (!ok) throw new Error(`This recording is damaged: ${why}.`);
}

/** Adds everybody up again. A recording whose own numbers disagree is not shown. */
export function parseCrowd(raw: unknown, check: unknown): Judged {
  const c = raw as Crowd, report = check as { runId?: string; verdict?: Judged["verdict"]; checks?: Check[]; conflictingRefs?: string[] };
  need(c?.schema === 1 && c.kind === "rush.audience", "unknown format");
  need(c.source === "measured" || c.source === "fixture", "unknown source");
  need(report?.runId === c.runId && report.verdict && report.checks?.length, "the check describes another run");
  const t = c.totals, counted = tally(c.actors);
  need(new Set(c.actors.map((a) => a.buyerId)).size === c.actors.length, "a buyer appears twice");
  need(c.actors.length === t.planned, "a buyer is missing");
  need(c.actors.every((a) => a.outcome in OUTCOMES), "it has an unknown ending");
  for (const o of Object.keys(OUTCOMES) as Outcome[]) need((counted[o] ?? 0) === (t.outcomes[o] ?? 0), `its total for "${o}" is wrong`);
  need(t.planned === t.started + t.dropped + t.neverStarted && t.started === t.finished + t.interrupted, "its totals do not add up");
  const seats = c.actors.filter((a) => a.outcome === "booked").map((a) => a.seatId);
  need(seats.every(Boolean), "somebody got a seat without a name");
  need(new Set(seats).size === seats.length || report.verdict === "OVERSOLD", "a seat was sold twice and the check did not notice");
  need(c.timeline.length > 0 && c.timeline.every((x, i, all) => i === 0 || x.atMs >= all[i - 1]!.atMs), "time runs backwards");
  const end = c.timeline.at(-1)!;
  need(end.arrived === t.started && end.booked === (t.outcomes.booked ?? 0) && end.booked + end.gone === t.finished, "its last count is not how it ended");
  need(report.verdict !== "ONE_WINNER" || (!c.stopped && !c.actors.some((a) => isUnfinished(a.outcome)) && report.checks.every((x) => x.ok)), "it was called complete although it is not");
  return { crowd: c, verdict: report.verdict, checks: report.checks, conflictingRefs: report.conflictingRefs ?? [] };
}

/** Seats with more than one order number, as far as the separate check and the buyers know. */
export function soldTwice({ crowd, conflictingRefs }: Judged): ReadonlySet<string> {
  const twice = new Set<string>(), seen = new Set<string>();
  for (const { seatId, orderId } of crowd.actors) {
    if (!seatId || !orderId) continue;
    if (seen.has(seatId) || conflictingRefs.includes(orderId)) twice.add(seatId);
    seen.add(seatId);
  }
  return twice;
}

export function tally(actors: readonly Actor[]): Partial<Record<Outcome, number>> {
  const n: Partial<Record<Outcome, number>> = {};
  for (const a of actors) n[a.outcome] = (n[a.outcome] ?? 0) + 1;
  return n;
}

export const endings = (c: Crowd) => (Object.keys(OUTCOMES) as Outcome[])
  .map((outcome) => ({ outcome, label: OUTCOMES[outcome], actors: c.actors.filter((a) => a.outcome === outcome) })).filter((g) => g.actors.length);

/** The last sample at or before a moment. */
export const tickAt = (ticks: readonly Tick[], ms: number): Tick => ticks.findLast((t) => t.atMs <= ms) ?? ticks[0]!;

/** A step line: a count stays what it was until the next sample. */
export function line(ticks: readonly Tick[], of: "waiting" | "shopping" | "booked", end: number, top: number, w: number, h: number): string {
  const x = (ms: number) => ((ms / end) * w).toFixed(1), y = (n: number) => (h - (n / top) * h).toFixed(1);
  return ticks.map((t, i) => (i === 0 ? `M${x(t.atMs)},${y(t[of])}` : `H${x(t.atMs)}V${y(t[of])}`)).join("");
}

const people = (n: number) => `${n} ${n === 1 ? "buyer" : "buyers"}`;
const were = (n: number) => (n === 1 ? "was" : "were");
const listed = (parts: string[]) => (parts.length > 1 ? `${parts.slice(0, -1).join(", ")} and ${parts.at(-1)}` : parts[0]);

/** The verdict in words. What is missing is named, not hidden. */
export function verdictWords({ crowd: c, verdict, checks }: Judged): { title: string; text: string; tone: "good" | "end" } {
  if (verdict === "ONE_WINNER") return { tone: "good", title: `All ${c.totals.planned.toLocaleString("en")} accounted for`, text: "Each buyer ended exactly once, and what they saw is what the database stored." };
  const failed = checks.filter((x) => !x.ok).map((x) => x.label);
  if (verdict !== "INCOMPLETE") return { tone: "end", title: verdict === "OVERSOLD" ? "A seat was sold twice" : "The check found a fault", text: `${listed(failed)}.` };
  const o = c.totals.outcomes, s = c.stopped;
  const missing = [o.never_started && `${people(o.never_started)} never arrived`, o.interrupted && `${o.interrupted} ${were(o.interrupted)} cut off`, o.dropped && `${o.dropped} ${were(o.dropped)} not sent`, o.failed && `${o.failed} got an answer that makes no sense`].filter(Boolean) as string[];
  const open = s ? [`${s.waiting} waiting`, `${s.shopping} shopping`, `${s.held} ${s.held === 1 ? "seat" : "seats"} held`, `${s.paying} ${s.paying === 1 ? "payment" : "payments"} under way`] : [];
  return {
    tone: "end", title: "Incomplete",
    text: [s && `${s.reason === "deadline" ? "The time limit ended this run" : "This run was stopped"} after ${(s.atMs / 1000).toFixed(1)} s.`,
      missing.length ? `${listed(missing)}.` : `Not confirmed: ${listed(failed)}.`, s && `Still open at that moment: ${listed(open)}.`].filter(Boolean).join(" "),
  };
}
