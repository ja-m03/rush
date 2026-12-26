// The operations view: what the service says about its last ten minutes, and the
// trace of one payment. contracts/operations.schema.json describes both. What
// could not be measured is null here and is never shown as a zero.
export type State = "open" | "done" | "unresolved";
export type Kind = "authorize" | "capture" | "void";
export interface Payment { trace: string; runId: string; seatId: string; operation: string; kind: Kind; state: State; attempts: number; startedAt: string; tookMs: number }
export interface Reading { jobsDue: number; jobsWorking: number; jobsLater: number; oldestOpenMs: number; oldestDueMs: number; exhausted: number; refused: number; unshown: number; oldestUnshownMs: number; waiting: number; shopping: number }
export interface Sample { seq: number; at: string; overMs: number; requests: number; errors: number; p95Ms: number | null; poolWaits: number; changes: number | null; database: Reading | null }
export interface View { service: string; at: string; everyMs: number; windowMs: number; lateMs: number; readAt: string | null; samples: readonly Sample[]; payments: readonly Payment[] | null; paymentsTotal: number }

export type What = "request" | "operation" | "attempt" | "answer" | "seat";
export interface Step { what: What; by: "api" | "database" | "worker" | "provider"; at: string; endedAt?: string; operation?: string; kind?: string; attempt?: number; worker?: string; result?: string; source?: string; leaseEndsAt?: string }
export interface Trace { trace: string; runId: string; seatId: string; buyerId: string; holdId: string; checkoutId: string; state: string; startedAt: string; readAt: string; steps: readonly Step[]; truncated: boolean }

function need(ok: unknown, why: string): asserts ok {
  if (!ok) throw new Error(`The service described itself in an unknown way: ${why}.`);
}
const isTime = (s: unknown) => typeof s === "string" && !Number.isNaN(Date.parse(s));
const isCount = (n: unknown) => Number.isSafeInteger(n) && (n as number) >= 0;
const counts = ["jobsDue", "jobsWorking", "jobsLater", "oldestOpenMs", "oldestDueMs", "exhausted", "refused", "unshown", "oldestUnshownMs", "waiting", "shopping"] as const;

export function parseView(raw: any): View {
  need(typeof raw?.service === "string" && isTime(raw.at) && [raw.everyMs, raw.windowMs, raw.lateMs, raw.paymentsTotal].every(isCount) && (raw.readAt === null || isTime(raw.readAt)), "its beginning");
  need(Array.isArray(raw.samples) && raw.samples.every((s: Sample) => isCount(s.seq) && isTime(s.at) && isCount(s.overMs) && isCount(s.requests) && isCount(s.errors) && isCount(s.poolWaits)
    && (s.p95Ms === null || s.p95Ms >= 0) && (s.changes === null || isCount(s.changes)) && (s.database === null || counts.every((k) => isCount(s.database![k])))), "a sample");
  need(raw.payments === null || (Array.isArray(raw.payments) && raw.payments.every((p: Payment) => p.runId && p.seatId && p.operation && ["open", "done", "unresolved"].includes(p.state) && isTime(p.startedAt) && isCount(p.tookMs) && isCount(p.attempts))), "a payment");
  return raw;
}
export function parseTrace(raw: any): Trace {
  need(raw?.trace && raw.runId && raw.seatId && raw.checkoutId && isTime(raw.startedAt) && isTime(raw.readAt) && Array.isArray(raw.steps) && raw.steps.length > 0, "a trace");
  need(raw.steps.every((s: Step) => ["request", "operation", "attempt", "answer", "seat"].includes(s.what) && isTime(s.at) && (s.endedAt === undefined || isTime(s.endedAt))), "a step of a trace");
  return raw;
}

/** Adds news to what is known. A restarted service counts from one again. */
export function merge(old: View | undefined, news: View): View {
  if (!old || old.service !== news.service) return news;
  const last = old.samples.at(-1)?.seq ?? 0, first = Date.parse(news.at) - news.windowMs;
  return { ...news, samples: [...old.samples, ...news.samples.filter((s) => s.seq > last)].filter((s) => Date.parse(s.at) >= first) };
}

export const span = (ms: number) => (ms < 10 ? `${ms.toFixed(1)} ms` : ms < 1000 ? `${Math.round(ms)} ms` : ms < 60_000 ? `${(ms / 1000).toFixed(1)} s` : ms < 3_600_000 ? `${Math.floor(ms / 60_000)} min ${Math.round((ms % 60_000) / 1000)} s` : `${(ms / 3_600_000).toFixed(1)} h`);
const many = (n: number) => n.toLocaleString("en");
export const plural = (n: number, one: string, more = `${one}s`) => `${many(n)} ${n === 1 ? one : more}`;

/** One line of the board. of gives the curve, null where nothing was measured. */
export interface Row { id: string; name: string; means: string; of: (s: Sample) => number | null; say: (s: Sample) => string; warn: (s: Sample) => boolean }
const db = (of: (r: Reading) => number) => (s: Sample) => (s.database ? of(s.database) : null);
const rate = (n: number, s: Sample) => (s.overMs ? (n * 1000) / s.overMs : 0);
const each = (n: number, s: Sample) => { const r = rate(n, s); return `${r < 100 ? r.toFixed(1) : many(Math.round(r))} a second`; };
const told = (s: Sample, say: (r: Reading) => string) => (s.database ? say(s.database) : "unknown");
export const rows: readonly Row[] = [
  { id: "traffic", name: "Traffic", means: "Requests to the sale each second. What this page asks for itself is not counted.", of: (s) => rate(s.requests, s), say: (s) => each(s.requests, s), warn: () => false },
  { id: "speed", name: "Answer time", means: "95 of 100 requests were answered within this. Without requests there is none.", of: (s) => s.p95Ms, say: (s) => (s.p95Ms === null ? "no requests" : `${span(s.p95Ms)}, of ${many(s.requests)}`), warn: () => false },
  { id: "errors", name: "Errors", means: "Requests the service failed to answer properly. “This seat is taken” is a correct answer and not an error.", of: (s) => s.errors, say: (s) => (s.requests ? `${many(s.errors)} of ${many(s.requests)}` : "no requests"), warn: (s) => s.errors > 0 },
  { id: "changes", name: "Seat changes", means: "Seats held, paid for, given back or sold, each second, as shown to spectators.", of: (s) => (s.changes === null ? null : rate(s.changes, s)), say: (s) => (s.changes === null ? "unknown" : each(s.changes, s)), warn: () => false },
  { id: "line", name: "People in line", means: "Waiting for their turn, in all waiting rooms together. Shopping are those who were let in.", of: db((r) => r.waiting), say: (s) => told(s, (r) => `${many(r.waiting)}, and ${many(r.shopping)} shopping`), warn: () => false },
  { id: "payments", name: "Payments under way", means: "Not finished yet: waiting for a worker, at work, or waiting for the next try.", of: db((r) => r.jobsDue + r.jobsWorking + r.jobsLater), say: (s) => told(s, (r) => { const n = r.jobsDue + r.jobsWorking + r.jobsLater; return n ? `${many(n)}, oldest ${span(r.oldestOpenMs)}` : "none"; }), warn: (s) => (s.database?.oldestDueMs ?? 0) > 5000 },
  { id: "behind", name: "Not shown yet", means: "Seat changes that are final but that spectators have not been shown. The sale does not wait for this.", of: db((r) => r.unshown), say: (s) => told(s, (r) => (r.unshown ? `${many(r.unshown)}, oldest ${span(r.oldestUnshownMs)}` : "none")), warn: (s) => (s.database?.oldestUnshownMs ?? 0) > 5000 },
  { id: "unresolved", name: "Needs somebody", means: "Payments nobody works on any more: out of tries, or refused. All of them, not only the last ten minutes.", of: db((r) => r.exhausted + r.refused), say: (s) => told(s, (r) => (r.exhausted + r.refused ? `${many(r.exhausted + r.refused)}` : "none")), warn: (s) => !!s.database && s.database.exhausted + s.database.refused > 0 },
];

/** The part of the curve between two gaps, as points from 0 to 1. A sample stands at its end. */
export function curve(samples: readonly Sample[], of: Row["of"], from: number, to: number): { top: number; parts: [number, number][][] } {
  const top = Math.max(1e-9, ...samples.map((s) => of(s) ?? 0)), parts: [number, number][][] = [];
  let open = false, last = 0;
  for (const s of samples) {
    const v = of(s), at = Date.parse(s.at);
    if (v === null) { open = false; continue; }
    if (!open || at - last > 3 * Math.max(s.overMs, 1000)) parts.push([]);
    parts.at(-1)!.push([(at - from) / (to - from), v / top]);
    open = true; last = at;
  }
  return { top, parts };
}

/** When the pictures begin: ten minutes ago, or later if there is nothing from before, but at least one minute ago. */
export function begin(v: View): number {
  const end = Date.parse(v.at), first = Math.min(end, ...v.samples.slice(0, 1).map((s) => Date.parse(s.at) - s.overMs), ...(v.payments ?? []).map((p) => Date.parse(p.startedAt)));
  return Math.max(end - v.windowMs, Math.min(first, end - 60_000));
}
/** The chart of payments goes from 10 ms to 100 s, ten times more with each line. What took longer stands at its top. */
export const height = (ms: number) => Math.min(Math.max((Math.log10(Math.max(ms, 1)) - 1) / 4, 0), 1);
export const isLate = (p: Payment, lateMs: number) => p.tookMs > lateMs;

/** What to look at first: nobody works on it, then late, slowest first. */
export function worth(v: View, most = 6): Payment[] {
  return (v.payments ?? []).filter((p) => p.state === "unresolved" || isLate(p, v.lateMs)).slice(0, most);
}

/** One sentence about how things stand. It never says that all is well without having looked. */
export function standing(v: View, now: number): { tone: "good" | "late" | "bad" | "unknown"; text: string } {
  if (v.payments === null || !v.readAt || now - Date.parse(v.readAt) > 5 * v.everyMs) return { tone: "unknown", text: "The database does not answer, so nobody can say how things stand." };
  const stuck = v.payments.filter((p) => p.state === "unresolved").length, late = v.payments.filter((p) => p.state !== "unresolved" && isLate(p, v.lateMs)), open = late.filter((p) => p.state === "open").length;
  if (stuck) return { tone: "bad", text: `${plural(stuck, "payment needs", "payments need")} somebody to look at ${stuck === 1 ? "it" : "them"}.` };
  if (late.length) return { tone: "late", text: `${plural(late.length, "payment step")} took longer than ${span(v.lateMs)}. ${open ? `${open === 1 ? "One is" : `${open} are`} still not finished.` : "All are finished now."}` };
  return { tone: "good", text: v.paymentsTotal ? `All ${plural(v.paymentsTotal, "payment step")} of the last ten minutes stayed within ${span(v.lateMs)}.` : "Nobody has paid in the last ten minutes." };
}

const did: Record<string, string> = { authorize: "Approve the payment", capture: "Collect the money", void: "Cancel the approval" };
const results: Record<string, string> = {
  settled: "answered", pending: "the provider had not decided yet", no_answer: "no answer", rejected: "the provider refused the request", contradiction: "the answer contradicts an earlier one", failed: "failed on our side",
};
export const doing = (kind = "") => did[kind] ?? kind;
const seats: Record<string, string> = { "seat.held": "Seat held", "checkout.started": "Payment starts", "seat.confirmed": "Seat sold", "payment.declined": "Declined, seat free again", "payment.expired": "Too late, seat free again", "hold.expired": "Hold ran out", "hold.cancelled": "Given back" };

/** One bar of the picture, in ms since the request. No end means it is not over. */
export interface Bar { key: string; name: string; note: string; tone: "work" | "lost" | "wait" | "open"; from: number; to?: number }
export interface Picture { bars: Bar[]; marks: { key: string; name: string; at: number }[]; endMs: number; why: string }

/** Takes a trace apart into work, waiting in between, and what changed. */
export function picture(t: Trace): Picture {
  const zero = Date.parse(t.startedAt), read = Date.parse(t.readAt) - zero, ms = (s: string) => Date.parse(s) - zero;
  const bars: Bar[] = [];
  let working = 0, lost = 0, waiting = 0, tries = 0;
  for (const op of t.steps.filter((s) => s.what === "operation")) {
    const mine = t.steps.filter((s) => s.what === "attempt" && s.operation === op.operation).sort((a, b) => a.attempt! - b.attempt!);
    let free = ms(op.at);
    const wait = (to: number, over: boolean, name = mine.length && free > ms(op.at) ? "Wait for the next try" : "Wait for a worker") => {
      if (to - free >= 1) { waiting += to - free; bars.push({ key: `${op.operation} wait ${free}`, name, note: over ? "" : "still waiting", tone: "wait", from: free, to: over ? to : undefined }); }
    };
    for (const a of mine) {
      wait(ms(a.at), true);
      const next = mine.find((b) => b.attempt === a.attempt! + 1), gone = !a.endedAt && (!!next || op.endedAt || Date.parse(a.leaseEndsAt ?? "") < Date.parse(t.readAt));
      const to = a.endedAt ? ms(a.endedAt) : gone ? Math.min(ms(a.leaseEndsAt ?? a.at), op.endedAt ? ms(op.endedAt) : Infinity, next ? ms(next.at) : Infinity) : undefined;
      const good = a.result === "settled" || (!a.result && !gone);
      if (good) working += (to ?? read) - ms(a.at); else { lost += (to ?? read) - ms(a.at); tries++; }
      bars.push({ key: `${op.operation} ${a.attempt}`, name: `${doing(op.kind)}, try ${a.attempt}`, note: a.result ? results[a.result] ?? a.result : gone ? "the worker never said how it ended" : "under way", tone: to === undefined ? "open" : good ? "work" : "lost", from: ms(a.at), to });
      free = to ?? read;
    }
    if (op.endedAt) wait(ms(op.endedAt), true, op.result === "done" ? "Wait until the provider reports by itself" : undefined);
    else if (!mine.some((a) => !a.endedAt && ms(a.at) <= read && Date.parse(a.leaseEndsAt ?? "") >= Date.parse(t.readAt))) wait(read, false);
  }
  const marks = t.steps.filter((s) => s.what === "seat" && s.kind !== "checkout.started").map((s) => ({ key: `${s.kind} ${s.at}`, name: seats[s.kind ?? ""] ?? s.kind ?? "", at: ms(s.at) })).filter((m) => m.at >= 0);
  const open = t.steps.some((s) => s.what === "operation" && !s.endedAt), endMs = Math.max(1, open ? read : 0, ...bars.map((b) => b.to ?? read), ...marks.map((m) => m.at));
  const stuck = t.steps.some((s) => s.what === "operation" && s.result === "exhausted");
  const why = `${open ? "So far" : "It took"} ${span(endMs)}${open ? "" : " from the request to the last answer"}. ${lost || waiting ? `${span(working)} was useful work${lost ? `, ${span(lost)} went into ${plural(tries, "try", "tries")} without a clear answer` : ""}${waiting ? `, and ${span(waiting)} was waiting` : ""}.` : "None of it was waiting."}${stuck ? " Nobody will try again by itself." : ""}`;
  return { bars: bars.sort((a, b) => a.from - b.from), marks, endMs, why };
}
