// The experiments: what they say, and the record of one. contracts/drill.schema.json
// is the published description.
import catalog from "../generated/drills.json";

export type Name = "rivals" | "double-click" | "late-approval" | "lost-reply" | "worker-restart" | "spectator";
export type Part = "buyers" | "api" | "database" | "worker" | "provider" | "spare" | "harness" | "spectator" | "cache";
export type Mark = "fault" | "start" | "refused" | "good";
export type SeatState = "AVAILABLE" | "HELD" | "PAYMENT_PENDING" | "CONFIRMED";
export type Fault = "none" | "answer_delayed" | "connection_cut" | "process_killed";

export interface Spec { name: Name; scenario: string; limitMs: number; fault: Fault; title: string; happens: string; trigger: string; expect: string }
export const drills = catalog as Spec[];

export interface Step { seq: number; atMs: number; clock: "client" | "database"; by: Part; text: string; mark?: Mark; seat?: SeatState; ref?: string; requestId?: string; pid?: number; attempt?: number }
export interface Request { buyer: string; does: string; key: string; sentMs: number; endedMs: number; status: number; code?: string; requestId?: string; replayed?: boolean }
export interface Drill {
  schema: 1; kind: "rush.drill"; source: "measured" | "fixture"; name: Name; runId: string; seatId: string; recordedAt: string; revision: string;
  stopped?: "asked" | "time"; tookMs: number; clockErrorMs: number; steps: Step[];
  parts: { id: Part; count: number; did: string }[];
  promises: { id: string; label: string; ok: boolean; found: string }[];
  evidence: { seat?: { receipts: { orderId: string }[] }; requests: Request[] };
}
export interface Check { runId: string; verdict: "ONE_WINNER" | "OVERSOLD" | "INCOMPLETE"; method: string; checks: { id: string; label: string; ok: boolean; detail: string }[] }
export interface Played { drill: Drill; check: Check }

/** Says how the fault is made. A crash never shares a label with something pretended. */
export const faults: Record<Fault, string> = {
  none: "Nothing is broken, only busy", answer_delayed: "Answer delayed on purpose", connection_cut: "Connection cut on purpose", process_killed: "Real crash",
};

/** Every state of the seat, in plain words. */
export const seatStates: Record<SeatState, { name: string; look: string; means: string }> = {
  AVAILABLE: { name: "Free", look: "available", means: "Anybody may take it." },
  HELD: { name: "Held", look: "held", means: "Set aside for one buyer for a short time. Not sold." },
  PAYMENT_PENDING: { name: "Paying", look: "paying", means: "Reserved while the payment is decided. Nobody else can take it, and it is not sold yet." },
  CONFIRMED: { name: "Sold", look: "sold", means: "Paid for and final, with an order number." },
};

/** Every state an experiment can be in, in plain words. */
export const phases = {
  preparing: { name: "Getting ready", means: "A new sale with one seat is made for this experiment, so nothing else can get in its way." },
  running: { name: "Running", means: "Real requests are going to the services on this computer." },
  draining: { name: "Finishing", means: "Nothing new begins. Open payments are finished and unpaid seats are given back." },
  checking: { name: "Checking", means: "A read-only program compares what both databases wrote down." },
} as const;
export type Busy = keyof typeof phases;
export const STATES = ["idle", "preparing", "running", "draining", "checking", "done", "failed"] as const;

/** Every way it can end, in plain words. */
export type End = "kept" | "broken" | "unchecked" | "asked" | "time";
export const ends: Record<End, { name: string; means: string }> = {
  kept: { name: "As promised", means: "Everything happened as expected, and a separate check agrees." },
  broken: { name: "Not as promised", means: "At least one thing below did not happen as expected. This is a bug worth reporting." },
  unchecked: { name: "Not confirmed", means: "The experiment ended as expected, but the separate check does not agree. Do not trust this result." },
  asked: { name: "Stopped", means: "You stopped it halfway, so nothing was proven. What had begun was finished or given back." },
  time: { name: "Out of time", means: "It took longer than allowed and was stopped, so nothing was proven. What had begun was finished or given back." },
};
export function endOf({ drill, check }: Played): End {
  if (drill.stopped) return drill.stopped;
  if (!drill.promises.length || drill.promises.some((p) => !p.ok)) return "broken";
  return check.verdict === "ONE_WINNER" ? "kept" : "unchecked";
}

export const partNames: Record<Part, { name: string; is: string }> = {
  buyers: { name: "Buyers", is: "Simulated people with real HTTP connections" },
  api: { name: "Booking service", is: "Answers every request" },
  database: { name: "Booking database", is: "Decides who gets the seat" },
  worker: { name: "Payment worker", is: "Takes payments to the payment service" },
  provider: { name: "Payment service", is: "Synthetic. No real money exists here" },
  spectator: { name: "Spectator", is: "Watches the sale live" },
  cache: { name: "Cache", is: "Holds places in the waiting line" },
  spare: { name: "Spare worker", is: "May be killed, works for one sale only" },
  harness: { name: "Test harness", is: "Starts and kills the spare worker" },
};
/** Who talks to whom. */
export const links: readonly (readonly [Part, Part])[] = [
  ["buyers", "api"], ["api", "database"], ["database", "worker"], ["worker", "provider"], ["spectator", "api"], ["cache", "api"], ["database", "spare"], ["spare", "provider"], ["harness", "spare"],
];

export const asked: Record<string, string> = { hold: "Take the seat", checkout: "Pay", cancel: "Give it back" };
export const answered = (r: Request): string =>
  r.status === 0 ? "no answer arrived" : r.replayed ? "yes, the same answer again" : r.status < 300 ? "yes" : r.code === "SEAT_UNAVAILABLE" ? "no, it is taken" : r.code ?? String(r.status);

export const seatAt = (d: Drill, applied: number): SeatState => d.steps.slice(0, applied).findLast((s) => s.seat)?.seat ?? "AVAILABLE";

function need(ok: unknown, why: string): asserts ok {
  if (!ok) throw new Error(`This recording is damaged: ${why}.`);
}

export function parseDrill(rawDrill: unknown, rawCheck: unknown, name: Name): Played {
  const drill = rawDrill as Drill, check = rawCheck as Check;
  need(drill?.schema === 1 && drill.kind === "rush.drill", "unknown format");
  need(drill.source === "measured" || drill.source === "fixture", "unknown source");
  need(drill.name === name, "it is about another experiment");
  need(check?.runId === drill.runId && Array.isArray(check.checks), "the check is about another run");
  need(Array.isArray(drill.steps) && Array.isArray(drill.promises) && Array.isArray(drill.evidence?.requests), "parts are missing");
  need(drill.stopped ? drill.promises.length === 0 : drill.promises.length > 0, "it does not say how it ended");
  need(Object.keys(partNames).every((id) => drill.parts?.filter((p) => p.id === id && Number.isSafeInteger(p.count)).length === 1), "it does not say who took part");
  const lit = new Set(drill.parts.filter((p) => p.count > 0).map((p) => p.id));
  drill.steps.forEach((s, i) => {
    need(s.seq === i + 1, "a step is missing");
    need(i === 0 || s.atMs >= drill.steps[i - 1]!.atMs, "time runs backwards");
    need(lit.has(s.by) || drill.stopped, `${partNames[s.by]?.name ?? s.by} acts without taking part`);
    need(!s.seat || s.seat in seatStates, "unknown seat state");
  });
  return { drill, check };
}
