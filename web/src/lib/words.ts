// Every sentence is built from the recording. Names, winners and timings are
// never written by hand, because the winner differs from run to run.
import type { Frame } from "./playback";
import type { Step, Trace } from "./trace";

export const ms = (us: number) => (us < 1000 ? `${us} µs` : `${(us / 1000).toFixed(us < 100_000 ? 1 : 0)} ms`);
export const stamp = (us: number) => `${(us / 1000).toFixed(3)} ms`;

export function stepText(step: Step, seat: string): string {
  switch (step.kind) {
    case "read.sent": return `Looks up ${seat}`;
    case "read.returned": return `Sees ${seat} ${step.seatState === "AVAILABLE" ? "available" : "taken"}`;
    case "barrier.released": return "Both have looked. Carries on";
    case "write.sent": return "Books it without checking again";
    case "request.sent": return `Asks to hold ${seat}`;
    case "claim.decided": return step.outcome === "held" ? "Gets the seat row first. Hold written" : `Gets the row after ${ms(step.rowWaitUs ?? 0)}. Already held`;
    case "reply.received": return { confirmed: "Told: confirmed", held: "Told: held for you", unavailable: "Told: unavailable", unknown: "No clear answer" }[step.outcome ?? "unknown"];
    case "checkout.sent": return "Checks out";
    case "checkout.accepted": return "Told: payment started";
    case "seat.confirmed": return "Payment approved. Order written";
    case "payment.captured": return "Payment captured, once";
    case "seat.final": return `Final read of ${seat}`;
  }
}

export function announce(trace: Trace, step: Step | undefined): string {
  if (!step) return "Ready at the start.";
  const name = trace.buyers.find((b) => b.buyerId === step.buyerId)?.name;
  return name ? `${name}: ${stepText(step, trace.seatId)}.` : `${stepText(step, trace.seatId)}.`;
}

export interface Story { headline: string; support: string }

export function story(trace: Trace, frame: Frame): Story {
  const [a, b] = trace.buyers;
  const { seatId } = trace;
  if (!frame.finished) {
    return trace.strategy === "baseline"
      ? { headline: "One seat. Two buyers.", support: `${a!.name} and ${b!.name} both want ${seatId}. This booking code checks the seat, then books it, and never checks again.` }
      : { headline: "Same seat. Same buyers.", support: `${a!.name} and ${b!.name} go for ${seatId} again. This time the database makes them take turns.` };
  }
  if (trace.strategy === "baseline" && frame.promises.length === 2)
    return { headline: "One seat. Two confirmations.", support: `${a!.name} and ${b!.name} both saw ${seatId} available before either had finished booking, so both were told yes.` };
  const decided = trace.steps.filter((s) => s.kind === "claim.decided");
  const won = decided.find((s) => s.outcome === "held"), lost = decided.find((s) => s.outcome === "unavailable");
  const name = (s?: Step) => trace.buyers.find((x) => x.buyerId === s?.buyerId)?.name;
  if (won && lost && frame.promises.length === 1)
    return { headline: "One seat. One order.", support: `${name(won)} reached the seat row first, paid, and got the only order. ${name(lost)} waited ${ms(lost.rowWaitUs ?? 0)} for the same row, found the seat held, and was told so.` };
  return { headline: "No clear result.", support: "Open the evidence to see which answer is missing." };
}

/** How long the seat was fought over: from the first request until each buyer had a first answer. Paying is not part of it. */
export const raceLength = (trace: Trace) => {
  const sent = trace.steps.filter((s) => s.kind === (trace.strategy === "baseline" ? "read.sent" : "request.sent"));
  const told = trace.buyers.map((b) => trace.steps.find((s) => s.kind === "reply.received" && s.buyerId === b.buyerId)!);
  return Math.max(...told.map((s) => s.atUs)) - Math.min(...sent.map((s) => s.atUs));
};

export const day = (iso: string) => new Intl.DateTimeFormat("en-GB", { day: "numeric", month: "short", year: "numeric", timeZone: "UTC" }).format(new Date(iso));
export const time = (iso: string) => `${new Date(iso).toISOString().slice(11, 19)} UTC`;
