// Runs k6 against a disposable stack and turns its summary into a few plain numbers.
import { existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { controls } from "./client.mjs";
import { exe, expect, root, run, tools } from "./lib.mjs";
import { query } from "./recovery.mjs";

export const k6Exe = existsSync(tools) ? readdirSync(tools).filter((d) => /^k6-/.test(d)).map((d) => join(tools, d, exe("k6"))).find(existsSync) ?? null : null;
export const k6Version = async () => (await run(k6Exe, ["version"], { capture: true })).stdout.trim().replace(/^k6(\.exe)? /, "");

/** What each profile sends, and what it needs to have been prepared. */
export const profiles = {
  look: { sends: "GET a seat, public", answers: ["ok"], line: "untouched" },
  join: { sends: "POST admissions, each by a buyer who was not in the line", answers: ["ok", "INTAKE_BUSY"], line: "long" },
  ask: { sends: "GET admissions/me, by buyers in a line of 2,000", answers: ["ok", "INTAKE_BUSY"], line: "filled" },
  claim: { sends: "POST a hold on a seat nobody else wants, then cancel it. One step is two requests", answers: ["ok"], line: "none" },
  rivals: { sends: "POST a hold, everybody on the same seat", answers: ["ok", "SEAT_UNAVAILABLE", "BUYER_ALREADY_HOLDS"], line: "none" },
};
const always = ["no_answer", "unexpected"];

/** A run with 10,000 sessions and 1,000 seats, and a line that suits the profile. */
async function prepare(stack, line) {
  expect(stack.disposable, "only a disposable stack is loaded");
  const ask = await controls(stack.origin), { status, body } = await ask("POST", "/v1/runs", { preset: "release" });
  expect(status === 201, `no run: ${status} ${JSON.stringify(body).slice(0, 200)}`);
  const buyers = body.buyers.map((b) => [b.buyerId, b.sessionToken]);
  const admin = (sql) => query(stack.toolEnv().RUSH_ADMIN_DATABASE_URL.replace(/\/postgres\?/, "/rush?"), sql);
  // Changing a sale's rules like this is only possible with the administrator of a throwaway database.
  if (line === "none") await admin(`DELETE FROM queues WHERE run_id = '${body.runId}'`);
  if (line === "long" || line === "filled") await admin(`UPDATE queues SET waiting_limit = 20000, slots = 1, admit_per_second = 1 WHERE run_id = '${body.runId}'`);
  if (line === "filled")
    for (let i = 0; i < 2000; i += 50) // side by side, but fewer than the door lets wait
      await Promise.all(buyers.slice(i, i + 50).map(async ([, session]) => {
        const r = await fetch(`${stack.origin}/v1/runs/${body.runId}/admissions`, { method: "POST", headers: { authorization: `Bearer ${session}`, "idempotency-key": "join:first" } });
        expect(r.status === 201, `joining answered ${r.status}`);
        await r.arrayBuffer();
      }));
  const seats = JSON.parse(await admin(`SELECT json_agg(seat_id ORDER BY seat_id) FROM seats WHERE run_id = '${body.runId}'`));
  return { run: body.runId, buyers: line === "filled" ? buyers.slice(0, 2000) : buyers, seats };
}

/**
 * One k6 run: the same request at one rate after another. `gap` seconds of rest
 * between the rates let what is still under way finish.
 */
export async function load(stack, { profile, rates, seconds, vus = 400, gap = 2, limits, name = profile }) {
  expect(k6Exe, "k6 is not here, run: rush bootstrap --bench");
  const { sends, answers, line } = profiles[profile], { run: runId, buyers, seats } = await prepare(stack, line);
  const dir = join(stack.dir, "k6"), file = (part) => join(dir, `${name}-${part}.json`);
  mkdirSync(dir, { recursive: true });
  let offset = 0;
  // k6 may send one more than planned. The gap keeps each buyer in one step.
  const steps = rates.map((rate, n) => { const s = { name: `at_${rate}`, profile, rate, seconds, startS: n * (seconds + gap), offset }; offset += rate * seconds + 10; return s; });
  expect(profile !== "join" || offset <= buyers.length, `${offset} people would have to join, there are ${buyers.length}`);
  // With limits, a run that is slow or incomplete makes k6 end with status 99.
  const thresholds = limits ? Object.fromEntries(steps.flatMap(({ name: s }) => [
    [`dropped_iterations{scenario:${s}}`, ["count==0"]], ...always.map((a) => [`answers{scenario:${s},answer:${a}}`, ["count==0"]]),
    ...answers.map((a) => [`served{scenario:${s},answer:${a}}`, [`p(95)<${limits.p95Ms}`]])])) : {};
  const plan = { run: runId, vus, steps, thresholds, answers: [...answers, ...always] };
  writeFileSync(file("plan"), JSON.stringify(plan)); writeFileSync(file("buyers"), JSON.stringify(buyers)); writeFileSync(file("seats"), JSON.stringify(seats));
  const startedAt = Date.now();
  const { code, stdout, stderr } = await run(k6Exe, ["run", "--quiet", "--no-usage-report", "--no-color", "--address", "", join(root, "load", "rush.js")],
    { capture: true, allow: [0, 99], env: { TARGET: stack.origin, PLAN: file("plan"), BUYERS: file("buyers"), SEATS: file("seats"), OUT: file("summary"), K6_NO_USAGE_REPORT: "true" } });
  expect(existsSync(file("summary")), `k6 left no summary: ${(stderr + stdout).slice(-600)}`);
  const summary = JSON.parse(readFileSync(file("summary"), "utf8")), of = (key) => summary.metrics[key]?.values ?? {};
  const round = (v) => (v === undefined ? null : Number(v.toFixed(2)));
  const results = steps.map((s) => {
    const at = `scenario:${s.name}`, counted = {}, latency = {};
    for (const a of plan.answers) {
      const n = of(`answers{${at},answer:${a}}`).count ?? 0, t = of(`served{${at},answer:${a}}`);
      if (n) { counted[a] = n; latency[a] = { count: n, p50Ms: round(t.med), p95Ms: round(t["p(95)"]), p99Ms: round(t["p(99)"]), maxMs: round(t.max) }; }
    }
    const planned = s.rate * s.seconds, sent = of(`iterations{${at}}`).count ?? 0, dropped = of(`dropped_iterations{${at}}`).count ?? 0;
    return { requestedPerSecond: s.rate, seconds: s.seconds, planned, sent, dropped, okPerSecond: round((counted.ok ?? 0) / s.seconds / (profile === "claim" ? 2 : 1)), answers: counted, latency };
  });
  const failedThresholds = Object.entries(summary.metrics).flatMap(([k, m]) => Object.entries(m.thresholds ?? {}).filter(([, t]) => !t.ok).map(([rule]) => `${k}: ${rule}`));
  const joined = profile === "join" ? await query(stack.toolEnv().RUSH_ADMIN_DATABASE_URL.replace(/\/postgres\?/, "/rush?"),
    `SELECT json_build_object('tickets', count(*), 'perSecond', round(count(*) / nullif(extract(epoch FROM max(enqueued_at) - min(enqueued_at)), 0), 1)) FROM queue_entries WHERE run_id = '${runId}'`).then(JSON.parse) : undefined;
  return { summary, buyers: buyers.length, seats: seats.length, joined, profile, sends, run: runId, startedAt, workers: vus, peakWorkers: of("vus").max ?? null, exitCode: code, failedThresholds, steps: results };
}
