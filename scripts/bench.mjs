// Measures this computer's RUSH, on throwaway stacks only. Every measured run gets
// a folder of its own that is never written again, also when it fails.
// `scripts/benchreport.mjs` turns the folders into tables.
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, readdirSync, renameSync, rmSync, statfsSync, writeFileSync } from "node:fs";
import { cpus, freemem } from "node:os";
import { join, relative, sep } from "node:path";
import { audience } from "./audience.mjs";
import { Instance } from "./instance.mjs";
import { bin, build, exe, expect, goEnv, goExe, machine, pgExe, redisExe, revision, root, run, sleep } from "./lib.mjs";
import { k6Exe, k6Version, load, profiles } from "./load.mjs";
import { query } from "./recovery.mjs";
import { watch } from "./watch.mjs";

export const published = join(root, "evidence", "benchmarks", "runs");
export const scratch = join(root, ".data", "bench", "runs");
const sha = (data) => createHash("sha256").update(data).digest("hex");
const round = (v, digits = 2) => (Number.isFinite(v) ? Number(v.toFixed(digits)) : null);
export const percentile = (sorted, p) => (sorted.length ? sorted[Math.min(sorted.length - 1, Math.ceil(p * sorted.length) - 1)] : null);
const spread = (values) => { const v = values.filter(Number.isFinite).sort((a, b) => a - b); return { count: v.length, p50Ms: round(percentile(v, 0.5)), p95Ms: round(percentile(v, 0.95)), p99Ms: round(percentile(v, 0.99)), maxMs: round(v.at(-1)) }; };

/** The one file the improvement changed, as it was before. */
export const before = { file: "internal/admission/admission.go", was: "load/before/admission.go.txt" };

/** The API with that one file swapped. The compiler does it, the source stays as it is. */
export async function buildBefore() {
  const overlay = join(root, ".data", "before-overlay.json");
  writeFileSync(overlay, JSON.stringify({ Replace: { [join(root, before.file)]: join(root, before.was) } }));
  await run(goExe, ["build", "-trimpath", "-overlay", overlay, "-ldflags", `-X rush/internal/build.Revision=${await revision()}`, "-o", join("bin", exe("api-before")), "./cmd/api"], { env: goEnv() });
}

const hostBusy = async (ms) => {
  const look = () => cpus().reduce((a, { times: t }) => ({ idle: a.idle + t.idle, all: a.all + t.user + t.nice + t.sys + t.irq + t.idle }), { idle: 0, all: 0 });
  const a = look(); await sleep(ms); const b = look();
  return round(1 - (b.idle - a.idle) / (b.all - a.all));
};

/** Refuses a computer that is too small, and says so before anything is started. */
export async function preflight(heavy) {
  expect(k6Exe, "k6 is not here, run: rush bootstrap --bench");
  const free = Math.round(freemem() / 2 ** 20), disk = Math.round(statfsSync(root).bavail * statfsSync(root).bsize / 2 ** 20), need = heavy ? { cpus: 8, memory: 6144, disk: 5120 } : { cpus: 2, memory: 1024, disk: 2048 };
  expect(cpus().length >= need.cpus, `this needs ${need.cpus} logical CPUs, there are ${cpus().length}`);
  expect(free >= need.memory, `this needs ${need.memory} MiB of free memory, ${free} are free`);
  expect(disk >= need.disk, `this needs ${need.disk} MiB of free disk, ${disk} are free`);
  expect(!heavy || !(await Instance.dev().apiLive()), "the normal stack is running and would take part of the computer. Stop it first: rush down");
  return { freeMemoryMiB: free, freeDiskMiB: disk };
}

async function versions() {
  const one = async (program, args, pattern) => pattern.exec((await run(program, args, { capture: true })).stdout)?.[1] ?? "unknown";
  return { go: await one(goExe, ["version"], /go(\S+)/), postgresql: await one(pgExe("postgres"), ["--version"], /(\d+\.\d+)/), redis: redisExe ? await one(redisExe, ["--version"], /v=(\S+)/) : null, k6: await k6Version(), node: process.versions.node };
}

const statementsSQL = `SELECT json_build_object('calls', sum(calls), 'runningMs', round(sum(total_exec_time)), 'planningMs', round(sum(total_plan_time)), 'plans', sum(plans)) FROM pg_stat_statements`;
const topSQL = `SELECT coalesce(json_agg(x), '[]') FROM (SELECT calls, round(total_exec_time) AS "runningMs", round(total_plan_time) AS "planningMs", round(mean_exec_time::numeric, 3) AS "meanMs", left(regexp_replace(query, '\\s+', ' ', 'g'), 160) AS statement
  FROM pg_stat_statements ORDER BY total_exec_time + total_plan_time DESC LIMIT 12) x`;
const countSQL = `SELECT json_build_object('calls', coalesce(sum(calls), 0), 'runningMs', round(coalesce(sum(total_exec_time), 0)), 'meanMs', round((sum(total_exec_time) / nullif(sum(calls), 0))::numeric, 3)) FROM pg_stat_statements WHERE query LIKE 'SELECT count(*) FROM queue_entries%AND ticket <%'`;

/** What a finished run left in the database: waits outside the API that no client can see. */
const waitsSQL = (id) => `SELECT json_build_object(
  'inLine', (SELECT coalesce(json_agg(extract(epoch FROM g.issued_at - e.enqueued_at) * 1000), '[]') FROM admission_grants g JOIN queue_entries e USING (run_id, ticket) WHERE g.run_id = '${id}'),
  'events', (SELECT coalesce(json_agg(extract(epoch FROM l.visible_at - e.occurred_at) * 1000), '[]') FROM stream_events l JOIN domain_events e USING (run_id, event_id) WHERE l.run_id = '${id}'),
  'payment', (SELECT coalesce(json_agg(extract(epoch FROM a.leased_at - j.created_at) * 1000), '[]') FROM jobs j JOIN job_attempts a USING (run_id, operation_key) WHERE j.run_id = '${id}' AND a.attempt = 1))`;

const series = (name, labels) => `${name}{${Object.entries(labels).map(([k, v]) => `${k}="${v}"`).join(",")}}`;

/** Boils everything that was seen down to a few numbers and one sample a second. */
export function digest(seen, generator) {
  const { looks, sessions, processor } = seen, first = looks[0], last = looks.at(-1), at = (l, program, key) => l[program]?.get(key) ?? null;
  const used = series("rush_db_connections", { pool: "sales", state: "used" }), waits = series("rush_db_pool_waits_total", { pool: "sales" }), waited = series("rush_db_pool_wait_seconds_total", { pool: "sales" });
  const grown = (key) => round((at(last, "api", key) ?? 0) - (at(first, "api", key) ?? 0));
  const peak = (program, key) => looks.reduce((m, l) => Math.max(m, at(l, program, key) ?? 0), 0);
  const busy = looks.slice(1).map((l, i) => 1 - (l.host.idle - looks[i].host.idle) / Math.max(1, l.host.all - looks[i].host.all));
  const doing = {};
  for (const x of sessions) for (const s of x.sessions) if (s.app !== "rush-bench") { const k = `${s.app || "other"}: ${s.state === "active" ? s.waits : s.state}`; doing[k] = (doing[k] ?? 0) + s.n; }
  const cores = {};
  const names = new Set(processor.flatMap((p) => Object.keys(p.seconds)));
  for (const n of names) {
    const each = processor.slice(1).map((p, i) => ((p.seconds[n] ?? 0) - (processor[i].seconds[n] ?? p.seconds[n] ?? 0)) / ((p.at - processor[i].at) / 1000)).filter((v) => v >= 0);
    if (each.length) cores[n] = { average: round(each.reduce((a, b) => a + b, 0) / each.length), peak: round(Math.max(...each)) };
  }
  const histogram = {};
  for (const [key, v] of last.api ?? []) {
    const m = /^rush_http_request_duration_seconds_bucket\{(.*)\}$/.exec(key);
    if (!m) continue;
    const n = v - (first.api?.get(key) ?? 0), le = /le="([^"]+)"/.exec(m[1])[1], who = m[1].replace(/,?le="[^"]+"/, "").replaceAll('"', "");
    if (n && !/ \/(metrics|health|local)/.test(who)) (histogram[who] ??= []).push([le, n]);
  }
  const bound = ([le]) => (le === "+Inf" ? Infinity : Number(le));
  for (const h of Object.values(histogram)) h.sort((a, b) => bound(a) - bound(b));
  const samples = looks.filter((_, i) => i % 2 === 0).map((l) => { const i = looks.indexOf(l); return { atMs: l.at - seen.startedAt, hostBusy: i ? round(busy[i - 1]) : null, poolUsed: at(l, "api", used), poolWaits: at(l, "api", waits), eventsWaiting: at(l, "api", "rush_projection_waiting_events"),
    lineWaiting: at(l, "api", series("rush_line_people", { state: "waiting" })), paymentsDue: at(l, "api", series("rush_payment_jobs", { state: "due" })) }; });
  return {
    samples,
    observed: {
      pool: { limit: peak("api", series("rush_db_connections_max", { pool: "sales" })), peakUsed: peak("api", used), waits: grown(waits), waitedSeconds: grown(waited) },
      databaseSessions: Object.fromEntries(Object.entries(doing).map(([k, n]) => [k, round(n / Math.max(1, sessions.length))]).filter(([, n]) => n >= 0.02).sort((a, b) => b[1] - a[1])),
      hostBusy: { average: round(busy.reduce((a, b) => a + b, 0) / Math.max(1, busy.length)), peak: round(Math.max(...busy)) }, cores, generatorCores: cores[generator] ?? null,
      eventsWaitingPeak: peak("api", "rush_projection_waiting_events"), oldestPaymentDueSecondsPeak: round(peak("api", "rush_payment_oldest_due_seconds")),
      serviceSecondsAtMost: histogram, // [limit in seconds, how many requests took no longer]
    },
  };
}

/** One measured run on a stack of its own. Whatever happens, it leaves a folder. */
async function measure({ kind, name, variant = "now", set, order, into, heavy }, body) {
  const generator = kind === "crowd" ? "sim" : "k6", label = [kind, name, variant].join("-"), startedAt = new Date(), id = `${startedAt.toISOString().slice(0, 19).replace(/[-:]/g, "")}-${label}`;
  const dir = join(into, id), part = `${dir}.part`;
  expect(!existsSync(dir), `${id} exists already, and measured runs are never written again`);
  rmSync(part, { recursive: true, force: true }); mkdirSync(part, { recursive: true });
  let quiet = await hostBusy(1500);
  for (let i = 0; quiet > 0.2 && i < 20; i++) quiet = await hostBusy(1500);
  const about = { schema: 1, kind: "rush.benchmark", source: "measured", id, set, order, scenario: { kind, name, variant }, generator, revision: await revision(), commit: existsSync(join(root, ".git")) ? undefined : "none, the project is not under version control here. The revision is a digest of the source",
    ...(variant === "before" ? { swapped: { ...before, sha256: sha(readFileSync(join(root, before.was))) } } : {}),
    machine: machine(), versions: await versions(), startedAt: startedAt.toISOString(), hostBusyBefore: quiet, warmUp: "one smoke crowd (200 buyers) on the same stack, not measured",
    topology: "load generator, API, payment worker, synthetic provider, PostgreSQL and Redis on one computer, over loopback", command: `node scripts/rush.mjs bench ${kind === "crowd" && variant === "now" && name === "release" ? "release" : set.replace(/^\S+ /, "")}${heavy ? " --heavy" : ""}` };
  const files = {}, keep = (file, value) => { const text = JSON.stringify(value, null, 1) + "\n"; writeFileSync(join(part, file), text); files[file] = sha(text); };
  let stack, result;
  try {
    stack = await Instance.disposable("bench", undefined, { cache: true, binaries: variant === "before" ? { api: "api-before" } : {}, postgresSettings: { shared_preload_libraries: "pg_stat_statements", "pg_stat_statements.track_planning": "on", "pg_stat_statements.track": "all" } });
    await stack.startPostgres(); await stack.migrate(); await stack.startAll();
    const admin = stack.toolEnv().RUSH_ADMIN_DATABASE_URL;
    await query(admin, "CREATE EXTENSION pg_stat_statements");
    const warm = await audience(stack, "smoke");
    expect(warm.code === 0 && warm.verified === 0, `the warm-up was not clean: ${warm.report.verdict}`);
    const { outcome, seen, statements } = await body(stack, keep, admin);
    const { samples, observed } = digest(seen, generator);
    observed.statements = statements;
    keep("samples.json", samples);
    result = { ...about, ...outcome, observed };
  } catch (error) {
    result = { ...about, clean: false, failed: String(error.message).replaceAll(root + sep, "").replaceAll(root, "").slice(0, 600) };
  } finally { await stack?.destroy(); }
  result.finishedAt = new Date().toISOString();
  result.files = files;
  writeFileSync(join(part, "run.json"), JSON.stringify(result, null, 1) + "\n");
  renameSync(part, dir);
  return result;
}

async function watched(stack, admin, work) {
  await query(admin, "SELECT pg_stat_statements_reset()");
  const stop = await watch(stack);
  let outcome, seen;
  try { outcome = await work(); } finally { seen = await stop(); }
  // Read before anybody checks the run, or the checker's own work would be in it.
  const statements = { ...JSON.parse(await query(admin, statementsSQL)), countingTheLine: JSON.parse(await query(admin, countSQL)), top: JSON.parse(await query(admin, topSQL)) };
  return { outcome, seen, statements };
}

/** Whole journeys: `sim` plays every buyer, then the separate checker looks at each of them. */
export const crowd = (preset, about) => measure({ ...about, kind: "crowd", name: preset }, async (stack, keep, admin) => {
  const dir = join(stack.dir, "measured"), path = join(dir, "journal.json");
  mkdirSync(dir, { recursive: true });
  const { outcome: sent, seen, statements } = await watched(stack, admin, () => run(bin("sim"), ["-url", stack.origin, "-provider", stack.providerOrigin, "-preset", preset, "-out", dir, "-heavy"], { capture: true, allow: [0, 3] }));
  const raw = readFileSync(path), journal = JSON.parse(raw), { actors, ...short } = journal;
  const t = performance.now(), check = await run(bin("verify"), ["complete", "-journal", path, journal.runId], { env: stack.toolEnv(), capture: true, allow: [0, 1, 2] });
  const report = check.stdout.trim() ? JSON.parse(check.stdout) : { verdict: "NO_VERDICT", error: check.stderr.trim() }, checkMs = Math.round(performance.now() - t);
  keep("journal.json", { ...short, actorsLeftOut: { count: actors.length, sha256OfTheWholeJournal: sha(raw), why: "one line for each buyer, more than a megabyte. The command makes a new one" } });
  keep("verification.json", report);
  const waits = JSON.parse(await query(admin.replace(/\/postgres\?/, "/rush?"), waitsSQL(journal.runId)));
  const ends = {};
  for (const a of actors) if (a.endedMs !== undefined) (ends[a.outcome] ??= []).push(a.endedMs - a.plannedMs);
  const { totals, traffic, latency, capacity, limits } = journal, unanswered = latency.filter((l) => ["none", "unavailable"].includes(l.answer)).reduce((n, l) => n + l.count, 0);
  const soldOutAt = journal.timeline.find((k) => k.booked >= capacity)?.atMs ?? null;
  // Clean: everybody planned was sent, nobody failed, every reply came, and the checker agrees.
  const clean = sent.code === 0 && totals.dropped + totals.neverStarted + totals.interrupted === 0 && !totals.outcomes.failed && unanswered === 0 && check.code === 0 && report.verdict === "ONE_WINNER";
  return { seen, statements, outcome: {
    clean, input: { preset, ...journal.manifest }, requested: { buyers: totals.planned, seats: capacity, arrivalsMs: limits.arrivalsMs, maxActors: limits.actors, maxConnections: limits.connections },
    actual: { started: totals.started, dropped: totals.dropped, neverStarted: totals.neverStarted, interrupted: totals.interrupted, outcomes: totals.outcomes, elapsedMs: journal.elapsedMs, soldOutAtMs: soldOutAt, ...traffic, unanswered },
    requests: latency, endToEnd: Object.fromEntries(Object.entries(ends).map(([k, v]) => [k, spread(v)])),
    waitedOutside: { inLine: spread(waits.inLine), untilPaymentStarted: spread(waits.payment), untilShown: spread(waits.events) },
    checked: { verdict: report.verdict, tookMs: checkMs, invariants: Object.fromEntries((report.invariants ?? []).map((i) => [i.id, i.status])) },
  } };
});

/** One kind of request at fixed rates, sent by k6. */
export const endpoint = (profile, { rates, seconds, vus, limits, ...about }) => measure({ ...about, kind: "endpoint", name: profile }, async (stack, keep, admin) => {
  const { outcome: r, seen, statements } = await watched(stack, admin, () => load(stack, { profile, rates, seconds, vus, limits }));
  const { summary, startedAt, ...rest } = r;
  keep("k6-summary.json", summary);
  const missed = r.steps.reduce((n, s) => n + (s.answers.no_answer ?? 0) + (s.answers.unexpected ?? 0), 0), dropped = r.steps.reduce((n, s) => n + s.dropped, 0);
  return { seen, statements, outcome: { clean: missed + dropped === 0 && r.exitCode === 0, input: { preset: "release", what: "its 10,000 sessions and 1,000 seats, without its crowd", line: profiles[profile].line }, ...rest } };
});

/** Whether everything here works at all, in about half a minute and on one stack. Too
 *  short and too slow to say how much can be served. */
const quick = { look: 200, ask: 100, join: 100, claim: 50, rivals: 50 };
export const smoke = ({ p95Ms = 150, ...about }) => measure({ ...about, kind: "endpoint", name: "smoke" }, async (stack, keep, admin) => {
  const { outcome: parts, seen, statements } = await watched(stack, admin, async () => {
    const all = {};
    for (const [profile, rate] of Object.entries(quick)) all[profile] = await load(stack, { profile, rates: [rate], seconds: 3, vus: 50, limits: { p95Ms } });
    return all;
  });
  keep("k6-summary.json", Object.fromEntries(Object.entries(parts).map(([p, r]) => [p, r.summary])));
  const short = Object.fromEntries(Object.entries(parts).map(([p, { summary, startedAt, ...rest }]) => [p, rest])), failedLimits = Object.values(parts).flatMap((r) => r.failedThresholds);
  return { seen, statements, outcome: { clean: Object.values(parts).every((r) => r.exitCode === 0), failedLimits, limits: { p95Ms, dropped: 0, unexpected: 0, unanswered: 0 }, parts: short } };
});

const order = (n, names) => (n % 2 ? [...names].reverse() : names);

/** What can be measured. All but smoke are heavy: they use the whole computer for minutes. */
export const plans = {
  smoke: { heavy: false, about: "every endpoint slowly, with limits, and 200 buyers", runs: (x) => x.smoke() },
  endpoints: { heavy: true, about: "each endpoint at rising rates, until it no longer keeps up", async runs(x) {
    const rates = { look: [2000, 4000, 8000, 12000], ask: [1000, 2000, 4000, 6000], claim: [200, 400, 600, 800], rivals: [250, 500, 750, 1000] };
    for (let n = 0; n < x.repeat; n++) for (const p of order(n, Object.keys(rates))) await x.endpoint(p, { rates: rates[p], seconds: 5 });
  } },
  ladder: { heavy: true, about: "2,500, 5,000 and 10,000 buyers for the same 1,000 seats in the same 30 seconds", async runs(x) {
    for (let n = 0; n < x.repeat; n++) for (const p of order(n, ["rung-2500", "rung-5000", "release"])) await x.crowd(p);
  } },
  compare: { heavy: true, about: "before and after the one change, in turns", async runs(x) {
    await buildBefore();
    for (let n = 0; n < x.repeat; n++) for (const variant of order(n, ["before", "after"])) {
      await x.endpoint("join", { rates: [1600], seconds: 6, variant });
      await x.crowd("release", { variant });
    }
  } },
  release: { heavy: true, about: "10,000 buyers once", runs: (x) => x.crowd("release") },
};

/** Runs one plan and returns its runs. say is called after each. */
export async function bench(name, { heavy = false, repeat = 3, into, p95Ms, say = () => {} } = {}) {
  const plan = plans[name];
  expect(plan, `name one of: ${Object.keys(plans).join(", ")}`);
  expect(!plan.heavy || heavy, `${name} uses the whole computer for minutes (${plan.about}). Ask for it with --heavy or CONFIRM_HEAVY=1`);
  expect(Number.isInteger(repeat) && repeat >= 1 && repeat <= 10, "repeat between 1 and 10 times");
  await preflight(plan.heavy);
  await build();
  const set = `${new Date().toISOString().slice(0, 19)}Z ${name}`, about = { set, into: into ?? (plan.heavy ? published : scratch), heavy: plan.heavy }, done = [];
  const did = (r) => { done.push(r); say(r); return r; };
  await plan.runs({ repeat, smoke: async () => did(await smoke({ ...about, p95Ms, order: 1 })), crowd: async (p, more) => did(await crowd(p, { ...about, ...more, order: done.length + 1 })), endpoint: async (p, more) => did(await endpoint(p, { ...about, ...more, order: done.length + 1 })) });
  return done;
}

/** One line for a person who waits. */
export function brief(r) {
  const head = `${r.clean ? "clean " : r.failed ? "FAILED" : "limit "} ${r.scenario.kind} ${r.scenario.name}${r.scenario.variant === "now" ? "" : ` (${r.scenario.variant})`}`;
  if (r.failed) return `${head}: ${r.failed}`;
  if (r.parts) return `${head}: ${Object.entries(r.parts).map(([p, { steps: [s] }]) => `${p} ${s.sent} sent, p95 ${Object.values(s.latency)[0]?.p95Ms} ms`).join(" | ")}${r.failedLimits.length ? `\n        over the limit: ${r.failedLimits.join("; ")}` : ""}`;
  if (r.scenario.kind === "endpoint") return `${head}: ${r.steps.map((s) => `${s.requestedPerSecond}/s: ${s.okPerSecond} ok${s.dropped ? `, ${s.dropped} not sent` : ""}, p95 ${(s.latency.ok ?? Object.values(s.latency)[0])?.p95Ms} ms`).join(" | ")}`;
  const j = r.requests.find((l) => l.request === "join" && l.answer === "ok");
  return `${head}: ${r.actual.started} of ${r.requested.buyers} buyers, ${r.actual.outcomes.booked} booked, joining p50 ${j?.p50Ms} ms, ${r.checked.verdict}`;
}
export const where = (r, into) => relative(root, join(into, r.id));
export const recent = (dir) => (existsSync(dir) ? readdirSync(dir).filter((d) => !d.endsWith(".part")).sort() : []);
