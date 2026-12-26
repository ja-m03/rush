// A pure reducer. The same steps always give the same picture, whether they
// came from a file or from a race that finished a moment ago.
import type { Outcome, Step, Trace } from "./trace";

export type BuyerPhase = "waiting" | "looking" | "saw-available" | "saw-taken" | "asking" | "writing" | "decided" | "paying" | "told";
export type SeatLook = "available" | "held" | "pending" | "confirmed" | "disputed";

export interface BuyerView {
  phase: BuyerPhase;
  outcome?: Outcome;
  ref?: string;
  steps: readonly Step[];
}

export interface Frame {
  applied: number;
  atUs: number;
  seat: SeatLook;
  buyers: Readonly<Record<string, BuyerView>>;
  /** Orders given to buyers so far, in order. A hold is not one. */
  promises: readonly string[];
  finished: boolean;
}

export function initialFrame(trace: Trace): Frame {
  return {
    applied: 0, atUs: 0, seat: "available", promises: [], finished: false,
    buyers: Object.fromEntries(trace.buyers.map((b) => [b.buyerId, { phase: "waiting", steps: [] } satisfies BuyerView])),
  };
}

const phaseAfter = (step: Step): BuyerPhase => {
  switch (step.kind) {
    case "read.sent": return "looking";
    case "read.returned": case "barrier.released": return step.seatState && step.seatState !== "AVAILABLE" ? "saw-taken" : "saw-available";
    case "write.sent": return "writing";
    case "request.sent": return "asking";
    case "claim.decided": return "decided";
    case "checkout.sent": case "checkout.accepted": case "seat.confirmed": return "paying";
    default: return "told";
  }
};

export function reduce(frame: Frame, step: Step): Frame {
  if (step.seq !== frame.applied + 1) throw new Error(`step ${step.seq} cannot follow step ${frame.applied}`);
  const base = { ...frame, applied: step.seq, atUs: step.atUs };
  if (step.kind === "seat.final") return { ...base, finished: true };

  const id = step.buyerId!;
  const before = frame.buyers[id];
  if (!before) throw new Error(`unknown buyer ${id}`);
  const settled = step.kind === "claim.decided" || step.kind === "seat.confirmed" || step.kind === "reply.received";
  const buyers = {
    ...frame.buyers,
    [id]: { ...before, phase: phaseAfter(step), steps: [...before.steps, step], ...(settled ? { outcome: step.outcome, ref: step.ref } : {}) },
  };
  const isPromise = settled && step.outcome === "confirmed" && !!step.ref && !frame.promises.includes(step.ref);
  const promises = isPromise ? [...frame.promises, step.ref!] : frame.promises;
  const seat: SeatLook = promises.length > 1 ? "disputed" : promises.length === 1 ? "confirmed"
    : step.kind === "checkout.accepted" ? "pending"
    : settled && step.outcome === "held" ? "held" : frame.seat;
  return { ...base, buyers, promises, seat };
}

/** Rebuilds the picture after the first `applied` steps. */
export function frameAt(trace: Trace, applied: number): Frame {
  return trace.steps.slice(0, applied).reduce(reduce, initialFrame(trace));
}

/** Every frame once, so seeking is a lookup. */
export function frames(trace: Trace): Frame[] {
  const all = [initialFrame(trace)];
  for (const step of trace.steps) all.push(reduce(all.at(-1)!, step));
  return all;
}
