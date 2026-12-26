// Recorded faults, checked at run time. contracts/recovery.schema.json is the
// published description.
export type Means = "process_killed" | "process_frozen" | "error_returned" | "connection_cut";

export interface Moment {
  atMs: number; text: string; mark?: Means | "start" | "refused";
  operation?: string; attempt?: number; worker?: string; pid?: number; ref?: string;
}
export interface Stored { seat: string; orderId: string | null; buyerId: string | null; orders: number; providerEffects: string[]; unfinishedJobs: number }

export interface Case {
  scenario: string; how: Means; title: string; happens: string; outcome: string;
  run: string; orderId: string; effectId: string; operation?: string;
  killedProcess?: number; replacementProcess?: number; restartDelayMs?: number;
  comparedRows: number; verdict: "ONE_WINNER"; before: Stored; after: Stored;
  hiddenTimelineRows?: number; timeline: Moment[];
}
export interface Recovery {
  schema: 1; kind: "rush.recovery"; source: "measured" | "fixture"; recordedAt: string; revision: string;
  settings: { leaseMs: number; defaultLeaseMs: number }; interrupted: number;
  means: Record<Means, string>; cases: Case[];
}

/** Short labels. A crash never shares one with an error made on purpose. */
export const label: Record<Means, string> = {
  process_killed: "Real crash", process_frozen: "Frozen on purpose", error_returned: "Error on purpose", connection_cut: "Connection cut on purpose",
};

function need(ok: unknown, why: string): asserts ok {
  if (!ok) throw new Error(`This recording is damaged: ${why}.`);
}

export function parseRecovery(raw: unknown): Recovery {
  const r = raw as Recovery;
  need(r?.schema === 1 && r.kind === "rush.recovery", "unknown format");
  need(r.source === "measured" || r.source === "fixture", "unknown source");
  need(Array.isArray(r.cases) && r.cases.length > 0, "it has no stories");
  for (const c of r.cases) {
    need(c.how in label && r.means?.[c.how], `${c.title} does not say how the fault was made`);
    need(c.verdict === "ONE_WINNER", `${c.title} did not pass its check`);
    need(c.after?.orders === 1 && c.after.orderId === c.orderId && c.after.unfinishedJobs === 0, `${c.title} does not end with one finished order`);
    need(c.timeline?.length > 0, `${c.title} has no timeline`);
    need(c.timeline.some((m) => m.mark === c.how), `${c.title} never shows its fault`);
    c.timeline.forEach((m, i) => need(i === 0 || m.atMs >= c.timeline[i - 1]!.atMs, `time runs backwards in ${c.title}`));
  }
  return r;
}
