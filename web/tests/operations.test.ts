import { describe, expect, it } from "vitest";
import { parseHistory } from "../src/lib/evidence";
import { begin, curve, height, merge, parseTrace, parseView, picture, type Reading, rows, type Sample, standing, type Trace, type View, worth } from "../src/lib/operations";
import { json, schema } from "./files";

const recorded = json("evidence", "operations", "late-payments.json");
const T = Date.parse("2026-12-25T10:00:00Z"), at = (ms: number) => new Date(T + ms).toISOString();
const calm: Reading = { jobsDue: 0, jobsWorking: 0, jobsLater: 0, oldestOpenMs: 0, oldestDueMs: 0, exhausted: 0, refused: 0, unshown: 0, oldestUnshownMs: 0, waiting: 0, shopping: 0 };
const sample = (seq: number, more: Partial<Sample> = {}): Sample => ({ seq, at: at(seq * 2000), overMs: 2000, requests: 4, errors: 0, p95Ms: 3, poolWaits: 0, changes: 2, database: calm, ...more });
const view = (more: Partial<View> = {}): View => ({ service: "svc_a", at: at(20_000), everyMs: 2000, windowMs: 600_000, lateMs: 2000, readAt: at(20_000), samples: [1, 2, 3].map((n) => sample(n)), payments: [], paymentsTotal: 0, ...more });

describe("the recording", () => {
  it("matches the published schema and is measured", () => {
    const validate = schema("operations");
    expect(validate(recorded), JSON.stringify(validate.errors?.slice(0, 3))).toBe(true);
  });
  it("leads from every late payment to its trace and its seat, and they agree", () => {
    const v = parseView(recorded.view), late = worth(v, 1000);
    expect(late.length).toBeGreaterThan(0);
    for (const p of late) {
      const t = parseTrace(recorded.traces[p.trace]), h = parseHistory(recorded.seats[`${p.runId}/${p.seatId}`], p.seatId);
      expect([t.runId, t.seatId]).toEqual([p.runId, p.seatId]);
      expect(h.changes.some((c) => c.kind === "checkout.started" && c.holdId === t.holdId), p.trace).toBe(true);
      const pic = picture(t), op = pic.bars.filter((b) => b.key.startsWith(p.operation));
      const length = Math.max(...op.map((b) => b.to ?? pic.endMs)) - Math.min(...op.map((b) => b.from));
      expect(Math.abs(length - p.tookMs), `${p.trace} ${p.kind}`).toBeLessThan(30);
    }
  });
});

it("never turns something unknown into a zero", () => {
  const blind = sample(4, { database: null, changes: null, p95Ms: null, requests: 0 });
  for (const r of rows.filter((r) => ["changes", "line", "payments", "behind", "unresolved"].includes(r.id))) {
    expect(r.of(blind), r.id).toBeNull();
    expect(r.say(blind), r.id).toBe("unknown");
    expect(r.warn(blind)).toBe(false);
  }
  expect(rows.find((r) => r.id === "speed")!.say(blind)).toBe("no requests");
  expect(standing(view({ payments: null }), T).tone).toBe("unknown");
  expect(standing(view(), T + 60_000).tone).toBe("unknown"); // the last reading is old
  expect(standing(view(), T + 20_000)).toEqual({ tone: "good", text: "Nobody has paid in the last ten minutes." });
});

it("breaks a curve where nothing was measured", () => {
  const samples = [sample(1), sample(2), sample(3, { database: null }), sample(4), sample(40)];
  const { parts } = curve(samples, rows.find((r) => r.id === "line")!.of, T, T + 100_000);
  expect(parts.map((p) => p.length)).toEqual([2, 1, 1]);
});

it("adds news once, forgets what is over, and starts again with a new service", () => {
  const old = view(), news = view({ samples: [sample(3), sample(4)], at: at(22_000) });
  expect(merge(old, news).samples.map((s) => s.seq)).toEqual([1, 2, 3, 4]);
  expect(merge(old, view({ samples: [], at: at(604_500) })).samples.map((s) => s.seq)).toEqual([3]);
  expect(merge(old, view({ service: "svc_b", samples: [sample(1)] })).samples).toHaveLength(1);
});

it("begins with the first thing known, but shows at least a minute and ten at most", () => {
  expect(begin(view({ at: at(300_000) }))).toBe(T); // the first sample covers two seconds
  expect(begin(view({ at: at(20_000) }))).toBe(T - 40_000);
  expect(begin(view({ at: at(900_000) }))).toBe(T + 300_000);
  expect(begin(view({ at: at(300_000), samples: [], payments: null }))).toBe(T + 240_000);
});

it("draws ten times slower one line higher, and never leaves the chart", () => {
  expect([10, 100, 1000, 10_000, 100_000].map(height)).toEqual([0, 0.25, 0.5, 0.75, 1]);
  expect([height(0), height(3), height(9_999_999)]).toEqual([0, 0, 1]);
});

const trace = (steps: Trace["steps"], readAt = at(9000)): Trace => ({ trace: "req_aaaaaaaaaaaaaaaa", runId: "run_a", seatId: "C-07", buyerId: "buyer-a", holdId: "hold_a", checkoutId: "chk_a", state: "CONFIRMED", startedAt: at(0), readAt, steps, truncated: false });
const op = { what: "operation", by: "database", operation: "chk_a:authorize", kind: "authorize" } as const, go = { ...op, what: "attempt", by: "worker" } as const;

describe("where the time went", () => {
  it("splits a payment into waiting, a lost try and work", () => {
    const p = picture(trace([{ ...op, at: at(0), endedAt: at(2510), result: "done" }, { ...go, attempt: 1, at: at(100), endedAt: at(2100), result: "no_answer", leaseEndsAt: at(15_100) }, { ...go, attempt: 2, at: at(2500), endedAt: at(2510), result: "settled", leaseEndsAt: at(17_500) }]));
    expect(p.bars.map((b) => [b.tone, b.from, b.to])).toEqual([["wait", 0, 100], ["lost", 100, 2100], ["wait", 2100, 2500], ["work", 2500, 2510]]);
    expect(p.why).toBe("It took 2.5 s from the request to the last answer. 10 ms was useful work, 2.0 s went into 1 try without a clear answer, and 500 ms was waiting.");
  });
  it("says so when a worker never told how its try ended", () => {
    const p = picture(trace([{ ...op, at: at(0), endedAt: at(3210), result: "done" }, { ...go, attempt: 1, at: at(10), leaseEndsAt: at(3010) }, { ...go, attempt: 2, at: at(3200), endedAt: at(3210), result: "settled", leaseEndsAt: at(6200) }]));
    expect(p.bars[1]).toMatchObject({ tone: "lost", from: 10, to: 3010, note: "the worker never said how it ended" });
  });
  it("leaves what is not over without an end", () => {
    const p = picture(trace([{ ...op, at: at(0) }, { ...go, attempt: 1, at: at(10), leaseEndsAt: at(15_000) }], at(1500)));
    expect(p.bars.at(-1)).toMatchObject({ tone: "open", from: 10, to: undefined });
    expect(p.why).toMatch(/^So far 1.5 s\./);
    const waiting = picture(trace([{ ...op, at: at(0) }], at(1500)));
    expect(waiting.bars).toEqual([expect.objectContaining({ tone: "wait", from: 0, to: undefined, note: "still waiting" })]);
  });
});

it.each<[string, (v: any) => void]>([["no samples", (v) => { delete v.samples; }], ["a payment without a seat", (v) => { v.payments[0].seatId = ""; }], ["a reading with a hole", (v) => { delete v.samples.find((s: Sample) => s.database).database.unshown; }]])("refuses a view with %s", (_, damage) => {
  const v = structuredClone(recorded.view);
  damage(v);
  expect(() => parseView(v)).toThrow("in an unknown way");
});
