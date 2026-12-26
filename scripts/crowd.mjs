// Large crowds against a disposable stack: a rush at the door, a lost cache, a
// killed API, and a measurement of what the cache is worth.
import { Agent, request } from "node:http";
import { existsSync, readFileSync } from "node:fs";
import { buyers } from "./client.mjs";
import { bin, expect, get, run, sleep } from "./lib.mjs";
import { query } from "./recovery.mjs";

const admin = (stack, sql) => {
  if (!stack.disposable) throw new Error("only the database of a disposable instance may be edited");
  return query(stack.toolEnv().RUSH_ADMIN_DATABASE_URL.replace(/\/postgres\?/, "/rush?"), sql);
};
const read = (stack, sql) => query(stack.toolEnv().RUSH_VERIFY_DATABASE_URL, sql);
const median = (values, p = 0.5) => [...values].sort((a, b) => a - b)[Math.min(values.length - 1, Math.floor(values.length * p))];
const round = (n, digits = 2) => Number(n.toFixed(digits));

/** One HTTP client with a bounded number of kept connections. */
export function client(origin, connections) {
  const { hostname, port } = new URL(origin), agent = new Agent({ keepAlive: true, maxSockets: connections });
  const ask = (method, path, { token, key, body } = {}) => new Promise((ok) => {
    const started = performance.now();
    const headers = { ...(token ? { authorization: `Bearer ${token}` } : {}), ...(key ? { "idempotency-key": key } : {}), ...(body ? {} : { "content-length": 0 }) };
    const r = request({ hostname, port, agent, method, path, headers }, (res) => {
      let text = "";
      res.on("data", (d) => (text += d));
      res.on("end", () => ok({ status: res.statusCode, retryAfter: res.headers["retry-after"], body: JSON.parse(text), ms: performance.now() - started }));
      res.on("error", (e) => ok({ status: 0, error: e.message }));
    });
    r.setTimeout(20_000, () => r.destroy(new Error("no answer in 20 s")));
    r.on("error", (e) => ok({ status: 0, error: e.message }));
    r.end(body && JSON.stringify(body));
  });
  return { ask, close: () => agent.destroy() };
}

/** A run with a waiting room for many people. The API only knows its frozen
 *  presets, so the extra people and the limits are written to the disposable
 *  database before anybody joins. */
export async function bigRun(stack, people, { slots, limit, ttlMs = 60_000, perSecond }) {
  const { run: id } = await buyers(stack.origin, "waiting-room"), word = `crowd-${id}`;
  const token = (i) => `${word}-${i}`;
  await admin(stack, `INSERT INTO buyers SELECT '${id}', 'crowd-' || i, i::text, 'Person ' || i,
      encode(sha256(convert_to(length('${word}-' || i) || ':' || '${word}-' || i, 'UTF8')), 'hex') FROM generate_series(1, ${people}) i;
    UPDATE queues SET slots = ${slots}, waiting_limit = ${limit}, grant_ttl_ms = ${ttlMs}, admit_per_second = ${perSecond} WHERE run_id = '${id}'`);
  return { id, at: `/v1/runs/${id}`, people, token, name: (i) => `crowd-${i}` };
}

const line = async (stack, id) => JSON.parse(await read(stack, `SELECT json_build_object('waiting', waiting, 'admitted', admitted, 'tickets', last_ticket, 'grants', last_grant, 'soldOut', closed_at IS NOT NULL) FROM queues WHERE run_id = '${id}'`));

/** What must be the same before and after a fault: seats, holds, orders, tickets and grants. */
async function stored(stack, id) {
  const rows = async (sql) => (await read(stack, sql)).split(/\r?\n/).filter(Boolean);
  const [seats, sales, tickets, grants] = await Promise.all([
    rows(`SELECT (seat_id, state, version, active_reservation_id) FROM seats WHERE run_id = '${id}' ORDER BY 1`),
    rows(`SELECT ('hold', reservation_id, seat_id, buyer_id, ticket, created_at, expires_at)::text FROM reservations WHERE run_id = '${id}' UNION ALL SELECT ('order', order_id, seat_id, buyer_id)::text FROM orders WHERE run_id = '${id}'`),
    rows(`SELECT (ticket, buyer_id, join_key, enqueued_at) FROM queue_entries WHERE run_id = '${id}'`),
    rows(`SELECT a FROM admission_grants a WHERE run_id = '${id}'`)]);
  return { seats, sales, tickets, grants };
}
function same(before, after) {
  expect(before.seats.join() === after.seats.join(), "a seat changed");
  for (const part of ["sales", "tickets", "grants"]) {
    const now = new Set(after[part]);
    for (const row of before[part]) expect(now.has(row), `${part}: lost or changed ${row}`);
  }
  return Object.fromEntries(Object.entries(before).map(([k, v]) => [k, v.length]));
}

const inside = async (stack, id) => (await read(stack, `SELECT buyer_id FROM queue_entries WHERE run_id = '${id}' AND state = 'ADMITTED' ORDER BY ticket`)).split(/\r?\n/).filter(Boolean).map((b) => Number(b.replace("crowd-", "")));

/** Everybody who is in leaves, and the next are called. Returns once `until` more were. */
async function churn(stack, big, http, until) {
  const start = (await line(stack, big.id)).grants;
  for (let i = 0; i < 400; i++) {
    for (const n of await inside(stack, big.id))
      if (!big.staying?.includes(n)) {
        const r = await http.ask("DELETE", `${big.at}/admissions/me`, { token: big.token(n) });
        expect(r.status === 200, `leaving: ${r.status} ${JSON.stringify(r.body ?? r.error)}`);
      }
    if ((await line(stack, big.id)).grants >= start + until) return;
    await sleep(20);
  }
  throw new Error("the line stopped moving");
}

/** Asks for the place of people all over the line and compares with a count in the database. */
async function positions(stack, big, http, from, sample = 40) {
  for (let attempt = 0; ; attempt++) {
    const truth = (await read(stack, `SELECT buyer_id || ' ' || row_number() OVER (ORDER BY ticket) - 1 FROM queue_entries WHERE run_id = '${big.id}' AND state = 'WAITING'`)).split(/\r?\n/).map((r) => r.split(" "));
    const chosen = Array.from({ length: sample }, (_, i) => truth[Math.floor((i * truth.length) / sample)]);
    const told = await Promise.all(chosen.map(([buyer]) => http.ask("GET", `${big.at}/admissions/me`, { token: big.token(buyer.replace("crowd-", "")) })));
    const wrong = told.filter((r, i) => r.status !== 200 || r.body.ahead !== Number(chosen[i][1]) || r.body.aheadFrom !== from);
    if (!wrong.length) return { asked: sample, waiting: truth.length, answeredBy: from, wrong: 0 };
    // Someone may have been called, or the copy may be 50 ms behind. A real mistake stays.
    if (attempt === 20) throw new Error(`${wrong.length} of ${sample} positions are wrong, wanted ${from}: ${JSON.stringify(wrong[0])}`);
    await sleep(100);
  }
}

const cache = async (stack) => {
  const { status, body } = await get(`${stack.origin}/health/ready`);
  return { status, cache: body.dependencies?.cache?.status, rebuilds: body.dependencies?.cache?.rebuilds };
};

async function memoryMiB(pid) {
  if (process.platform !== "win32") return round(Number((await run("ps", ["-o", "rss=", "-p", pid], { capture: true })).stdout) / 1024, 0);
  const { stdout } = await run("tasklist", ["/FI", `PID eq ${pid}`, "/FO", "CSV", "/NH"], { capture: true });
  return round(Number(/"([\d.,\s]+) K"/.exec(stdout)[1].replace(/\D/g, "")) / 1024, 0);
}

/** F18: far more people than the line may hold, all at once. */
export async function rush(stack) {
  const connections = 500, limit = 600;
  const big = await bigRun(stack, 3000, { slots: 20, limit, perSecond: 1000 });
  const http = client(stack.origin, connections), calm = client(stack.origin, 4);
  const pid = readFileSync(stack.service("api").pidFile, "utf8").trim(), before = await memoryMiB(pid);
  try {
    for (let i = 1; i <= 2; i++) expect((await calm.ask("POST", `${big.at}/admissions`, { token: big.token(i), key: `join-${i}-0` })).status === 201, "the first two could not join");
    for (let i = 0; i < 100 && (await line(stack, big.id)).admitted < 2; i++) await sleep(20);
    // New connections arrive over half a second, because the operating system has a queue of its own for them.
    const started = performance.now(), answers = [];
    let next = 3, busy = true;
    const crowd = Promise.all(Array.from({ length: connections }, async (_, c) => {
      await sleep(c);
      for (let n = next++; n <= big.people; n = next++) answers.push({ n, ...(await http.ask("POST", `${big.at}/admissions`, { token: big.token(n), key: `join-${n}-0` })) });
    })).finally(() => { busy = false; });
    // Meanwhile somebody who is already in buys a seat, and others look at theirs.
    const tookPart = [];
    const buying = (async () => {
      const held = await calm.ask("POST", `${big.at}/holds`, { token: big.token(1), key: "during-the-rush", body: { seatId: "C-05" } });
      const paid = await calm.ask("POST", `${big.at}/holds/${held.body.holdId}/checkout`, { token: big.token(1), key: "pay-in-the-rush" });
      expect(held.status === 201 && paid.status === 202, `buying during the rush: ${held.status} ${paid.status}`);
      let v;
      do { await sleep(20); v = (await calm.ask("GET", `${big.at}/checkouts/${paid.body.checkoutId}`)).body; } while (v.status === "pending");
      expect(v.status === "confirmed", `the payment ended as ${v.status}`);
      return { duringTheRush: busy, ms: round(performance.now() - started, 0) };
    })();
    const watching = (async () => {
      while (busy) { const r = await calm.ask("GET", `${big.at}/admissions/me`, { token: big.token(2) }); expect(r.status === 200 && r.body.state === "ADMITTED", `asking during the rush: ${r.status}`); tookPart.push(r.ms); }
    })();
    const [bought] = await Promise.all([buying, crowd, watching]);
    const ms = performance.now() - started, count = {};
    for (const a of answers) { const k = a.status === 201 ? "joined" : a.body?.code ?? a.error ?? a.status; count[k] = (count[k] ?? 0) + 1; }
    expect(Object.keys(count).every((k) => ["joined", "QUEUE_FULL", "INTAKE_BUSY"].includes(k)), `other answers: ${JSON.stringify(count)}`);
    expect(count.QUEUE_FULL > 0 && count.INTAKE_BUSY > 0, `both limits have to be reached: ${JSON.stringify(count)}`);
    expect(answers.filter((a) => a.status === 429).every((a) => a.retryAfter === "1" && a.body.retryable), "a refusal without advice");
    const after = await line(stack, big.id);
    expect(after.tickets === count.joined + 2 && after.waiting <= limit, `tickets ${after.tickets}, joined ${count.joined}, waiting ${after.waiting}`);
    expect((await stack.live("api")) && readFileSync(stack.service("api").pidFile, "utf8").trim() === pid, "the API was restarted");
    // The same people with the same keys get in as soon as there is room.
    const refused = answers.find((a) => a.status === 429).n;
    await churn(stack, { ...big, staying: [1, 2] }, calm, 10);
    const again = await calm.ask("POST", `${big.at}/admissions`, { token: big.token(refused), key: `join-${refused}-0` });
    expect(again.status === 201, `coming back: ${again.status} ${JSON.stringify(again.body)}`);
    return { big, result: { people: big.people, connections, lineLimit: limit, answers: count, ms: round(ms, 0), requestsPerSecond: Math.round(answers.length / (ms / 1000)),
      serverErrors: 0, purchase: bought, askingWhileItWasBusy: { requests: tookPart.length, p50Ms: round(median(tookPart)), p95Ms: round(median(tookPart, 0.95)), maxMs: round(Math.max(...tookPart)) },
      sameProcess: true, memoryMiB: { before, after: await memoryMiB(pid) } } };
  } finally { http.close(); calm.close(); }
}

/** F15: Redis is killed under a moving line and comes back empty. */
export async function loseCache(stack, big) {
  const http = client(stack.origin, 8);
  big.staying = [1, 2];
  try {
    const held = await http.ask("POST", `${big.at}/holds`, { token: big.token(2), key: "before-the-loss", body: { seatId: "C-06" } });
    expect(held.status === 201, `holding a seat: ${held.status}`);
    const warm = await positions(stack, big, http, "cache"), ready = await cache(stack), before = await stored(stack, big.id);
    expect(ready.cache === "ok", `cache ${ready.cache}`);
    await stack.crashCache();
    const lost = await http.ask("GET", `${big.at}/admissions/me`, { token: big.token(2) });
    expect(lost.status === 200 && lost.body.state === "ADMITTED", "a grant was lost with the cache");
    const cold = await positions(stack, big, http, "database"), down = await cache(stack);
    expect(down.status === 200 && down.cache === "unavailable", `without Redis: ${JSON.stringify(down)}`);
    await churn(stack, big, http, 60); // the line keeps moving without it
    const moved = await line(stack, big.id);
    const started = performance.now();
    await stack.startCache();
    const up = performance.now();
    expect((await query(stack.toolEnv().RUSH_VERIFY_DATABASE_URL, "SELECT 1")) === "1", "the database is gone");
    let now;
    do { now = await cache(stack); } while (now.cache !== "ok" && performance.now() - up < 5000);
    const back = performance.now(), rebuilt = await positions(stack, big, http, "cache");
    const kept = same(before, await stored(stack, big.id));
    const said = readFileSync(stack.service("api").log, "utf8").split("\n").filter((l) => l.includes('"position cache"')).map((l) => JSON.parse(l).condition);
    expect(said.slice(-3).join() === "unavailable,rebuilding,ok", `the log says ${said}`);
    return { before: warm, without: cold, readiness: down, calledWithoutRedis: moved.grants - before.grants.length, redisStartMs: round(up - started, 0), usableAfterMs: round(back - up, 0), rebuilt, conditionsInLog: said, unchangedRows: kept };
  } finally { http.close(); }
}

/** The API, and with it the only dispatcher, is killed while it is calling people. */
export async function loseDispatcher(stack, big) {
  let http = client(stack.origin, 8);
  try {
    const before = await stored(stack, big.id), kill = await stack.prepareCrash("api");
    const busy = churn(stack, big, http, 1e9).catch(() => {}); // until the API is gone
    for (let i = 0; i < 200 && (await line(stack, big.id)).grants < before.grants.length + 30; i++) await sleep(5);
    const killed = performance.now(), pid = await kill();
    await busy;
    http.close();
    const atKill = await stored(stack, big.id);
    await stack.start("api");
    const restarted = performance.now();
    http = client(stack.origin, 8);
    await churn(stack, big, http, 30);
    const kept = same(before, atKill) && same(atKill, await stored(stack, big.id));
    return { killedProcess: pid, calledBeforeTheKill: atKill.grants.length - before.grants.length, restartMs: round(restarted - killed, 0), calledAfterwards: (await line(stack, big.id)).grants - atKill.grants.length, unchangedRows: kept };
  } finally { http.close(); }
}

/** The remaining seats are sold, and everybody still waiting is told. */
export async function sellOut(stack, big) {
  const http = client(stack.origin, 8);
  try {
    const waiting = (await line(stack, big.id)).waiting, hold = await http.ask("GET", `${big.at}/seats/C-06`);
    const buy = async (n, seat, holdId) => {
      holdId ??= (await http.ask("POST", `${big.at}/holds`, { token: big.token(n), key: `last-seats-${n}`, body: { seatId: seat } })).body.holdId;
      const paid = await http.ask("POST", `${big.at}/holds/${holdId}/checkout`, { token: big.token(n), key: `last-pay-${n}` });
      expect(paid.status === 202, `${seat}: ${paid.status} ${JSON.stringify(paid.body)}`);
    };
    const shoppers = (await inside(stack, big.id)).filter((n) => !big.staying.includes(n));
    await Promise.all([hold.body.state === "HELD" ? buy(2, "C-06", hold.body.holdId) : buy(shoppers[3], "C-06"), ...["C-07", "C-08", "C-09"].map((seat, i) => buy(shoppers[i], seat))]);
    let end;
    for (let i = 0; i < 300 && !(end = await line(stack, big.id)).soldOut; i++) await sleep(20);
    expect(end.soldOut && end.waiting === 0 && end.admitted === 0, `the line did not end: ${JSON.stringify(end)}`);
    const late = await http.ask("POST", `${big.at}/admissions`, { token: big.token(big.people), key: "after-the-end" });
    expect((late.status === 409 && late.body.code === "SOLD_OUT") || late.status === 200, `joining afterwards: ${late.status}`);
    const { code, stdout } = await run(bin("verify"), ["run", big.id], { env: stack.toolEnv(), capture: true, allow: [0, 1, 2] });
    const report = JSON.parse(stdout), check = report.checks.find((c) => c.id === "LINE");
    expect(code === 0 && report.verdict === "ONE_WINNER" && check.ok, `verdict ${report.verdict}: ${JSON.stringify(report.checks.filter((c) => !c.ok))}`);
    return { waitingWhenItSoldOut: waiting, tickets: end.tickets, grants: end.grants, verdict: report.verdict, line: check.detail };
  } finally { http.close(); }
}

/** F19: two crowds with the same names, keys and seats at the same moment. */
export async function twoCrowds(stack) {
  const runs = (await Promise.all([1, 2].map(() => run(bin("sim"), ["-url", stack.origin, "-preset", "waiting-room"], { capture: true })))).map((r) => r.stdout.trim());
  expect(new Set(runs).size === 2, "both used the same run");
  const reports = await Promise.all(runs.map(async (id) => JSON.parse((await run(bin("verify"), ["run", id], { env: stack.toolEnv(), capture: true, allow: [0, 1, 2] })).stdout)));
  const rooms = await Promise.all(runs.map(async (id) => (await get(`${stack.origin}/v1/runs/${id}/admissions`)).body));
  const sales = await Promise.all(runs.map(async (id) => (await Promise.all(["C-05", "C-06", "C-07", "C-08", "C-09"].map(async (seat) => (await get(`${stack.origin}/v1/runs/${id}/seats/${seat}/history`)).body))).flatMap((h) => h.receipts.map((r) => r.orderId))));
  for (const [i, r] of reports.entries()) expect(r.verdict === "ONE_WINNER" && r.checks.every((c) => c.ok), `${runs[i]}: ${JSON.stringify(r.checks.filter((c) => !c.ok))}`);
  expect(rooms.every((r) => r.tickets.map((t) => t.ticket).join() === rooms[0].tickets.map((t) => t.ticket).join() && r.tickets.length === 12), "each line has to count from 1 to 12 on its own");
  expect(sales.every((s) => s.length === 5) && new Set(sales.flat()).size === 10, "an order appears in both runs");
  const crossed = Number(await read(stack, `SELECT count(*) FROM domain_events e JOIN reservations r USING (reservation_id) WHERE e.run_id <> r.run_id`));
  expect(crossed === 0, `${crossed} events belong to another run`);
  return { runs, verdicts: reports.map((r) => r.verdict), ordersInBoth: 0, eventsOfTheOtherRun: crossed };
}

/** What the cache is worth: the same questions over HTTP, with Redis and without,
 *  in the order A B B A. The database gives the right answer in both cases. */
export async function measure(stack) {
  const connections = 16, depths = [100, 1000, 10_000], arms = ["redis", "postgres", "postgres", "redis"];
  const lines = [];
  for (const depth of depths) {
    const big = await bigRun(stack, depth + 1, { slots: 1, limit: depth + 1, ttlMs: 900_000, perSecond: 1 });
    await admin(stack, `WITH q AS (UPDATE queues SET last_ticket = ${depth + 1}, waiting = ${depth + 1}, revision = 1 WHERE run_id = '${big.id}' RETURNING run_id)
      INSERT INTO queue_entries (run_id, ticket, buyer_id, join_key, enqueued_at, revision) SELECT run_id, i, 'crowd-' || i, 'measured-' || i, now(), 1 FROM q, generate_series(1, ${depth + 1}) i`);
    lines.push({ depth, big, redis: [], postgres: [] });
  }
  await admin(stack, "ANALYZE queue_entries");
  const load = async (path, seconds = 2) => {
    const http = client(stack.origin, connections), ms = [], end = performance.now() + seconds * 1000, started = performance.now();
    await Promise.all(Array.from({ length: connections }, async () => { while (performance.now() < end) { const [p, token, from] = path(); const r = await http.ask("GET", p, { token }); expect(r.status === 200 && (!from || r.body.aheadFrom === from), `${r.status} ${JSON.stringify(r.body ?? r.error)}`); ms.push(r.ms); } }));
    http.close();
    return { requestsPerSecond: Math.round(ms.length / ((performance.now() - started) / 1000)), p50Ms: round(median(ms)), p95Ms: round(median(ms, 0.95)) };
  };
  const ceiling = [];
  for (const arm of arms) {
    await stack.start("api", { env: arm === "redis" ? {} : { RUSH_REDIS_URL: "" } });
    for (let i = 0; i < 100 && (await cache(stack)).cache !== (arm === "redis" ? "ok" : "not_configured"); i++) await sleep(20);
    await load(() => ["/health/live"], 0.5); // both start warm
    ceiling.push((await load(() => ["/health/live"])).requestsPerSecond);
    for (const l of lines) l[arm].push(await load(() => { const n = 2 + Math.floor(Math.random() * l.depth); return [`${l.big.at}/admissions/me`, l.big.token(n), arm === "redis" ? "cache" : "database"]; }));
  }
  await stack.start("api");
  const mean = (rounds) => Object.fromEntries(Object.keys(rounds[0]).map((k) => [k, round(rounds.reduce((sum, r) => sum + r[k], 0) / rounds.length)]));
  return { question: "GET /v1/runs/{run}/admissions/me for random people in the line", connections, secondsPerRound: 2, order: arms, generatorCeilingPerSecond: Math.min(...ceiling),
    results: lines.map((l) => ({ waiting: l.depth, redis: mean(l.redis), postgres: mean(l.postgres), rounds: { redis: l.redis, postgres: l.postgres } })) };
}

export function explainMeasurement(m, { revision, machine }) {
  const rows = m.results.map((r) => `${String(r.waiting).padStart(8)} | ${["redis", "postgres"].map((a) => `${String(Math.round(r[a].requestsPerSecond)).padStart(7)} /s  p50 ${r[a].p50Ms.toFixed(2).padStart(6)} ms  p95 ${r[a].p95Ms.toFixed(2).padStart(6)} ms`).join(" | ")}`);
  return ["What the position cache is worth", "", `Measured by \`rush gate p08\` at ${revision} on ${machine.cpu}, ${machine.logicalCpus} logical CPUs, ${machine.os}.`,
    `${m.question}, ${m.connections} connections, ${m.secondsPerRound} s a round, rounds in the order ${m.order.join(", ")}.`,
    `Clients, API, PostgreSQL and Redis share one machine. The load generator alone reaches about ${m.generatorCeilingPerSecond} requests per second here.`,
    "Every request also reads the ticket from PostgreSQL. Only the number of people ahead comes from the cache.", "",
    ` waiting | with Redis                                 | PostgreSQL only`, ...rows, ""].join("\n");
}
