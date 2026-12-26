// The recording format, checked at run time. contracts/trace.schema.json is
// the published description and tests/contract.test.ts keeps the two aligned.

export type Strategy = "baseline" | "protected";
export type StepKind =
  | "read.sent" | "read.returned" | "barrier.released" | "write.sent"
  | "request.sent" | "claim.decided" | "reply.received"
  | "checkout.sent" | "checkout.accepted" | "seat.confirmed" | "payment.captured" | "seat.final";
export type Outcome = "confirmed" | "held" | "unavailable" | "unknown";

export interface Step {
  seq: number;
  atUs: number;
  clock: "client" | "database";
  kind: StepKind;
  buyerId?: string;
  seatState?: string;
  seatVersion?: number;
  outcome?: Outcome;
  ref?: string;
  rowWaitUs?: number;
}

export interface Buyer { buyerId: string; alias: string; name: string }

export interface Reply {
  buyerId: string;
  status: Outcome;
  ref?: string;
  code?: string;
  holdId?: string;
  checkoutId?: string;
  httpStatus?: number;
  backendPid: number;
  sentUs: number;
  receivedUs: number;
}

export interface Trace {
  schema: 1;
  kind: "rush.duel";
  source: "measured" | "fixture";
  strategy: Strategy;
  stage: "receipt";
  runId: string;
  seatId: string;
  event: string;
  venue: string;
  recordedAt: string;
  revision: string;
  manifest: { id: string; sha256: string; seed: number };
  timing: { forced: boolean; description: string; clockErrorUs: number };
  environment: { os: string; logicalCpus: number; go: string; postgresql: string; topology: string };
  buyers: Buyer[];
  steps: Step[];
  replies: Reply[];
  issued: { ref: string; buyerId: string; seatId: string; issuedAt: string }[];
  final: { seatState: string; holderBuyerId?: string; ref?: string; seatVersion: number; occupiedSeats: number; capacity: number };
}

export interface Report {
  runId: string;
  verdict: "ONE_WINNER" | "OVERSOLD" | "INCOMPLETE";
  method: string;
  verifiedAt: string;
  distinctRefs: number;
  /** What the payment provider's own records show. Only protected runs pay. */
  payments?: { requests: number; authorizations: number; captures: number; voids: number; declines: number };
  conflictingRefs: string[];
  seatCountAlone: string;
  checks: { id: string; label: string; ok: boolean; detail: string }[];
}

export interface Run { trace: Trace; report: Report }

const kinds: ReadonlySet<string> = new Set<StepKind>([
  "read.sent", "read.returned", "barrier.released", "write.sent", "request.sent", "claim.decided", "reply.received",
  "checkout.sent", "checkout.accepted", "seat.confirmed", "payment.captured", "seat.final",
]);

function need(ok: unknown, why: string): asserts ok {
  if (!ok) throw new Error(`This recording is damaged: ${why}.`);
}

/** Rejects a recording that is truncated, reordered or describes another run. */
export function parseRun(rawTrace: unknown, rawReport: unknown): Run {
  const trace = rawTrace as Trace, report = rawReport as Report;
  need(trace?.schema === 1 && trace.kind === "rush.duel", "unknown format");
  need(trace.source === "measured" || trace.source === "fixture", "unknown source");
  need(trace.strategy === "baseline" || trace.strategy === "protected", "unknown strategy");
  need(trace.stage === "receipt", "it stops before anybody had an order");
  need(Array.isArray(trace.buyers) && trace.buyers.length === 2, "it needs two buyers");
  const known = new Set(trace.buyers.map((b) => b.buyerId));
  need(known.size === 2, "buyers repeat");
  need(Array.isArray(trace.steps) && trace.steps.length > 0, "it has no steps");
  trace.steps.forEach((s, i) => {
    need(s.seq === i + 1, `step ${i + 1} is missing`);
    need(kinds.has(s.kind), `unknown step ${s.kind}`);
    need(i === 0 || s.atUs >= trace.steps[i - 1]!.atUs, "time runs backwards");
    need(s.kind === "seat.final" || known.has(s.buyerId ?? ""), "a step names an unknown buyer");
  });
  need(trace.steps.at(-1)!.kind === "seat.final", "the ending is missing");
  need(trace.buyers.every((b) => trace.replies.some((r) => r.buyerId === b.buyerId)), "a buyer has no reply");
  need(report?.runId === trace.runId, "its check belongs to another run");
  need(["ONE_WINNER", "OVERSOLD", "INCOMPLETE"].includes(report.verdict), "its check has no verdict");
  return { trace, report };
}
