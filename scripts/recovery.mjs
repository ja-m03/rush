// Ends real processes at chosen moments, starts new ones on the same storage,
// and compares what was stored before and after. Disposable stacks only.
import { existsSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { buyers } from "./client.mjs";
import { bin, expect, pgExe, run, sleep } from "./lib.mjs";

export const boundaries = {
  leased: "before it asks the payment service",
  answered: "after the payment service has acted, before booking knows",
  uncommitted: "with everything written but not saved",
  committed: "right after saving",
};

/** How a fault was made. A crash and an error on purpose are never the same thing. */
export const means = {
  process_killed: "Real crash. The operating system ended the process without warning.",
  process_frozen: "Process held still on purpose, then released. Nothing crashed.",
  error_returned: "Error returned on purpose. No process stopped.",
  connection_cut: "Connection closed on purpose. No process stopped.",
};

const ms = (column) => `round(extract(epoch FROM ${column}) * 1000, 1)::float8`;
const list = (fields, from, order) =>
  `(SELECT coalesce(json_agg(json_build_object(${Object.entries(fields).map(([k, v]) => `'${k}', ${v}`).join(", ")}) ORDER BY ${order}), '[]') FROM ${from})`;

export async function query(url, sql) {
  const { stdout } = await run(pgExe("psql"), ["-XAtq", "-v", "ON_ERROR_STOP=1", "-c", sql, url], { capture: true });
  return stdout.trim();
}

/** Everything both databases have stored about one run, read as the verifier's role. */
export async function facts(stack, id) {
  const env = stack.toolEnv();
  const booking = `SELECT json_build_object(
    'seat', (SELECT json_build_object('state', s.state, 'version', s.version, 'orderId', o.order_id, 'buyerId', o.buyer_id)
      FROM seats s LEFT JOIN orders o USING (run_id, seat_id) WHERE s.run_id = '${id}' AND s.seat_id = 'C-07'),
    'orders', ${list({ orderId: "order_id", buyerId: "buyer_id", authorizationId: "authorization_id", at: ms("confirmed_at") }, `orders WHERE run_id = '${id}'`, "order_id")},
    'receipts', ${list({ orderId: "order_id", buyerId: "buyer_id" }, `receipt_ledger WHERE run_id = '${id}'`, "order_id")},
    'changes', ${list({ version: "seat_version", kind: "kind", buyerId: "buyer_id", at: ms("occurred_at") }, `domain_events WHERE run_id = '${id}'`, "seat_id, seat_version")},
    'answers', ${list({ operation: "operation_key", status: "status", source: "source", effect: "effect", effectId: "effect_id", lease: "lease_token", at: ms("received_at") },
      `payment_answers WHERE run_id = '${id}'`, "received_at, operation_key")},
    'attempts', ${list({ operation: "a.operation_key", attempt: "a.attempt", worker: "a.worker_id", pid: "w.pid", at: ms("a.leased_at"), leaseUntil: ms("a.lease_expires_at") },
      `job_attempts a JOIN workers w USING (worker_id) WHERE a.run_id = '${id}'`, "a.leased_at, a.operation_key")},
    'open', (SELECT count(*) FROM jobs WHERE run_id = '${id}' AND state = 'OPEN'))`;
  const provider = `SELECT json_build_object(
    'operations', ${list({ operation: "o.operation_key", kind: "o.kind", outcome: "o.outcome", id: "coalesce(s.effect_id, o.authorization_id)", at: ms("o.accepted_at") },
      `operations o LEFT JOIN settlements s USING (run_id, operation_key) WHERE o.run_id = '${id}'`, "o.accepted_at")},
    'requests', ${list({ operation: "operation_key", handling: "handling", at: ms("received_at") }, `attempts WHERE run_id = '${id}'`, "received_at")})`;
  const [b, p] = await Promise.all([query(env.RUSH_VERIFY_DATABASE_URL, booking), query(env.RUSH_PROVIDER_VERIFY_DATABASE_URL, provider)]);
  return { ...JSON.parse(b), ...JSON.parse(p) };
}

/** Whatever was stored before must still be there, unchanged. New rows are fine. */
export function kept(before, after) {
  let compared = 0;
  for (const part of ["orders", "receipts", "changes", "answers", "attempts", "operations", "requests"]) {
    const now = new Set(after[part].map((x) => JSON.stringify(x)));
    for (const x of before[part]) {
      expect(now.has(JSON.stringify(x)), `${part} lost or changed ${JSON.stringify(x)}`);
      compared++;
    }
  }
  return compared;
}

/** A separate program with read-only access to both databases decides. */
export async function verified(stack, id, want = "ONE_WINNER") {
  const { stdout } = await run(bin("verify"), ["run", id], { env: stack.toolEnv(), capture: true, allow: [0, 1, 2] });
  const report = JSON.parse(stdout);
  expect(report.verdict === want, stdout);
  return report;
}

const summary = (f) => ({
  seat: f.seat.state, orderId: f.seat.orderId ?? null, buyerId: f.seat.buyerId ?? null,
  orders: f.orders.length, providerEffects: f.operations.map((o) => `${o.outcome} ${o.id ?? ""}`.trim()), unfinishedJobs: f.open,
});

const work = { authorize: "ask for approval", capture: "collect the money", void: "give the money back" };
const answered = { approved: "The payment service approves", declined: "The payment service declines", captured: "The payment service collects the money", voided: "The payment service gives the money back" };
const stored = {
  "seat.held": "holds the seat", "checkout.started": "checks out, and the payment becomes a stored job",
  "seat.confirmed": "Order, receipt and sold seat are saved", "payment.declined": "The seat is freed", "payment.expired": "The time to pay is over and the seat is freed",
};
const settledBy = { reply: "from the reply", lookup: "after looking the payment up", callback: "from the payment service's own message" };

/** One story in time order, from the stored rows and the marks this harness made. */
export function timeline(f, names, marks = [], only) {
  const steps = [...marks];
  const add = (at, text, extra = {}) => steps.push({ at, text, ...extra });
  for (const c of f.changes) {
    const name = names[c.buyerId], own = c.kind === "seat.held" || c.kind === "checkout.started";
    const order = c.kind === "seat.confirmed" ? f.orders.find((o) => o.buyerId === c.buyerId)?.orderId : undefined;
    add(c.at, own ? `${name} ${stored[c.kind]}` : `${stored[c.kind]} (${name})`, order ? { ref: order } : {});
  }
  const latest = {};
  for (const a of f.attempts) {
    latest[a.operation] = a.attempt;
    add(a.at, `Worker takes the job: ${work[a.operation.split(":")[1]]}`, { operation: a.operation, attempt: a.attempt, worker: a.worker, pid: a.pid });
  }
  for (const o of f.operations) add(o.at, answered[o.outcome], { operation: o.operation, ref: o.id });
  for (const a of f.answers.filter((x) => x.effect === "settled")) add(a.at, `Booking notes the result ${settledBy[a.source]}`, { operation: a.operation });
  const sorted = steps.filter((s) => !only || only(s)).sort((a, b) => a.at - b.at);
  const from = sorted[0].at;
  return sorted.map(({ at, ...s }) => ({ atMs: Math.round(at - from), ...s }));
}

const logOf = (stack, program) => (existsSync(stack.service(program).log) ? readFileSync(stack.service(program).log, "utf8") : "");
async function untilLogged(stack, program, message, operations) {
  for (let i = 0; i < 1000; i++) {
    const seen = logOf(stack, program).split("\n").filter((l) => l.includes(`"msg":"${message}"`)).map((l) => JSON.parse(l)).flatMap((l) => [l.operation, `${l.boundary}@${l.operation}`]);
    if (operations.every((o) => seen.includes(o))) return;
    await sleep(10);
  }
  throw new Error(`the ${program} never logged "${message}" for ${operations}`);
}

/** Runs the crash test worker until every named operation stands still at its boundary. */
async function stopAt(stack, stops, env = {}) {
  await stack.start("worker", { binary: "worker-crashtest", env: { ...env, RUSH_PAUSE: stops.map((s) => s.join("@")).join() } });
  await untilLogged(stack, "worker", "standing still for a test", stops.map((s) => s.join("@")));
}

const names = (b) => ({ [b.ids[0]]: "Mara", [b.ids[1]]: "Jonah" });
async function scenario(stack, b, i, name) {
  const r = await fetch(`${stack.providerOrigin}/test/runs/${b.run}/buyers/${b.ids[i]}/scenario`, { method: "PUT", body: JSON.stringify({ name }) });
  expect(r.status === 200, `scenario ${name}: ${r.status}`);
}

/** Four payments that are each about to need one kind of work. Nobody works yet. */
async function prepare(stack) {
  const cases = await Promise.all([
    (async () => { const b = await buyers(stack.origin); return { b, kind: "authorize", ...(await b.buy(0, "approve")) }; })(),
    (async () => { const b = await buyers(stack.origin); return { b, kind: "capture", ...(await b.buy(0, "capture")) }; })(),
    (async () => { // declined, then sold to the other buyer
      const b = await buyers(stack.origin, "payments");
      await scenario(stack, b, 0, "decline");
      return { b, kind: "authorize", declined: true, ...(await b.buy(0, "decline")) };
    })(),
    (async () => { // out of time before anybody asked, and the seat already has a new owner
      const b = await buyers(stack.origin, "late-approval");
      const slow = await b.buy(0, "too-late");
      while (Date.now() <= Date.parse(slow.paymentDeadline)) await sleep(10);
      await b.buy(1, "next");
      return { b, kind: "void", ...slow };
    })(),
  ]);
  await Promise.all(cases.slice(0, 2).map(({ b }) => b.hold(1, "rival-hold")));
  return cases.map((c) => ({ ...c, operation: `${c.checkoutId}:${c.kind}` }));
}

/** Kills the worker with four operations stopped at one boundary, then lets a new process finish. */
export async function killAt(stack, boundary) {
  const cases = await prepare(stack);
  const stops = cases.map((c) => [boundary, c.operation]);
  // Once the approved sale is saved, its money still has to be collected. The
  // same process must not get around to that before it dies.
  if (boundary === "committed") stops.push(["leased", `${cases[0].checkoutId}:capture`]);
  await stopAt(stack, stops);
  const unsaved = Number(await query(stack.toolEnv().RUSH_ADMIN_DATABASE_URL,
    "SELECT count(*) FROM pg_stat_activity WHERE application_name = 'rush-worker' AND state = 'idle in transaction'"));
  expect(unsaved === (boundary === "uncommitted" ? cases.length : 0), `${boundary}: ${unsaved} open transactions before the kill`);
  const kill = await stack.prepareCrash("worker");
  const killedAt = Date.now();
  const pid = await kill();
  const before = await Promise.all(cases.map((c) => facts(stack, c.b.run)));
  await stack.start("worker");
  const out = await Promise.all(cases.map(async (c, i) => {
    await c.b.settled(c.checkoutId);
    if (c.declined) await c.b.settled((await c.b.buy(1, "next")).checkoutId);
    for (let n = 0; n < 500 && (await facts(stack, c.b.run)).open; n++) await sleep(20);
    const after = await facts(stack, c.b.run), then = before[i];
    const where = `${boundary}, ${c.declined ? "decline" : c.kind}`;
    const compared = kept(then, after);

    // What the crash left behind has to be exactly what the boundary promises.
    const effect = (f) => f.operations.find((o) => o.operation === c.operation);
    const answer = (f) => f.answers.find((a) => a.operation === c.operation && a.status !== "pending");
    expect(!!effect(then) === (boundary !== "leased"), `${where}: provider effect at the kill: ${JSON.stringify(effect(then))}`);
    expect(!!answer(then) === (boundary === "committed"), `${where}: booking had ${JSON.stringify(answer(then))} at the kill`);
    expect(!effect(then) || effect(after).id === effect(then).id, `${where}: another effect after the restart`);

    const tries = after.attempts.filter((a) => a.operation === c.operation);
    const second = tries[1], first = tries[0];
    expect(first.pid === pid, `${where}: the first attempt was made by ${first.pid}, killed ${pid}`);
    expect(tries.length === (boundary === "committed" ? 1 : 2) && (!second || (second.pid !== pid && second.at >= first.leaseUntil)), `${where}: attempts ${JSON.stringify(tries)}`);
    const report = await verified(stack, c.b.run);
    const want = { authorizations: c.kind === "void" ? 2 : 1, captures: 1, voids: c.kind === "void" ? 1 : 0, declines: c.declined ? 1 : 0 };
    for (const [k, v] of Object.entries(want)) expect(report.payments[k] === v, `${where}: ${k} ${report.payments[k]}, wanted ${v}`);
    expect(after.orders.length === 1 && after.orders[0].buyerId === c.b.ids[c.kind === "void" || c.declined ? 1 : 0], `${where}: ${JSON.stringify(after.orders)}`);

    const replacement = Number(readFileSync(stack.service("worker").pidFile, "utf8"));
    if (boundary === "committed" && i === 0)
      expect(then.open === 1 && after.attempts.find((a) => a.operation.endsWith(":capture") && a.attempt === 2)?.pid === replacement, `${where}: the money was not left to the next worker`);
    const startedAt = Number(await query(stack.toolEnv().RUSH_VERIFY_DATABASE_URL, `SELECT ${ms("max(started_at)")} FROM workers`));
    const end = Math.max(...after.answers.filter((a) => a.operation.startsWith(c.checkoutId)).map((a) => a.at));
    return {
      boundary, operation: c.operation, work: c.declined ? "authorize, declined" : c.kind, run: c.b.run, killedProcess: pid, replacementProcess: replacement,
      attempts: tries.map((a) => ({ attempt: a.attempt, worker: a.worker, pid: a.pid })), effectId: effect(after).id, orderId: after.orders[0].orderId,
      restartDelayMs: Math.round(startedAt - killedAt), finishedAfterKillMs: Math.max(0, Math.round(end - killedAt)), openTransactionAtKill: boundary === "uncommitted", comparedRows: compared, verdict: report.verdict,
      before: summary(then), after: summary(after),
      timeline: timeline(after, names(c.b), [
        { at: killedAt, text: `The worker is killed, ${boundaries[boundary]}`, pid, mark: "process_killed" },
        { at: startedAt, text: "A new worker starts", pid: replacement, mark: "start" }], (s) => !/Jonah/.test(s.text) || c.kind === "void" || c.declined),
    };
  }));
  await stack.stop("worker");
  return out;
}

/** The settings people run: a 15 second lease, and a payment service that also reports by itself. */
export async function withDefaults(stack) {
  const [silent, told] = await Promise.all([0, 1].map(async () => { const b = await buyers(stack.origin); return { b, ...(await b.buy(0, "default")) }; }));
  await Promise.all([silent, told].map(({ b }) => b.hold(1, "rival-hold")));
  const key = (c) => `${c.checkoutId}:authorize`;
  // The payment service also sends its own message about the second payment. The
  // worker dies while it is taking that in, so the message has to come again.
  await stopAt(stack, [["leased", key(silent)], ["answered", key(told)], ["uncommitted", key(told)]]);
  const kill = await stack.prepareCrash("worker");
  const killedAt = Date.now(), pid = await kill();
  const before = await Promise.all([silent, told].map((c) => facts(stack, c.b.run)));
  await stack.start("worker");
  const out = await Promise.all([silent, told].map(async (c, i) => {
    await c.b.settled(c.checkoutId);
    const after = await facts(stack, c.b.run), answer = after.answers.find((a) => a.operation === key(c));
    const report = await verified(stack, c.b.run);
    expect(report.payments.captures === 1 && report.payments.authorizations === 1, JSON.stringify(report.payments));
    return { killedAt: ["before asking", "after the approval"][i], run: c.b.run, finishedBy: answer.source, orderAfterKillMs: Math.round(answer.at - killedAt),
      attempts: after.attempts.filter((a) => a.operation === key(c)).length, comparedRows: kept(before[i], after), verdict: report.verdict };
  }));
  expect(before.every((f) => f.orders.length === 0 && f.seat.state === "PAYMENT_PENDING"), "a sale was finished before the kill");
  // Without an answer only the lease helps. With one, the payment service's own message is faster.
  expect(out[0].finishedBy === "reply" && out[0].attempts === 2 && out[0].orderAfterKillMs > 14_000 && out[0].orderAfterKillMs < 18_000, JSON.stringify(out));
  expect(out[1].finishedBy === "callback" && out[1].attempts === 1 && out[1].orderAfterKillMs > 0 && out[1].orderAfterKillMs < 10_000, JSON.stringify(out));
  return { killedProcess: pid, cases: out };
}

/** F23: a worker is held still until another one has finished its job, then wakes up. */
export async function sleeper(stack) {
  const b = await buyers(stack.origin);
  const paying = await b.buy(0, "sleeper");
  await b.hold(1, "rival-hold");
  const operation = `${paying.checkoutId}:authorize`;
  const resume = join(stack.dir, "resume");
  rmSync(resume, { force: true });
  await stopAt(stack, [["answered", operation]], { RUSH_RESUME_FILE: resume });
  const then = await facts(stack, b.run), heldAt = Date.now();
  await stack.start("spare");
  await b.settled(paying.checkoutId);
  const settled = await facts(stack, b.run);
  const wokenAt = Date.now();
  writeFileSync(resume, "");
  await untilLogged(stack, "worker", "answer ignored", [operation]);
  const ignored = logOf(stack, "worker").split("\n").filter((l) => l.includes("answer ignored")).map((l) => JSON.parse(l)).find((l) => l.operation === operation);
  const after = await facts(stack, b.run);
  expect(JSON.stringify(after) === JSON.stringify(settled), `the returning worker changed something: ${JSON.stringify([settled, after])}`);
  const [first, second] = after.attempts.filter((a) => a.operation === operation);
  expect(first.pid !== second.pid && after.answers.find((a) => a.operation === operation).lease === 2, JSON.stringify(after.attempts));
  const report = await verified(stack, b.run);
  await Promise.all([stack.stop("worker"), stack.stop("spare")]);
  return {
    run: b.run, operation, attempts: [first, second].map(({ attempt, worker, pid }) => ({ attempt, worker, pid })), ignored: ignored.reason,
    orderId: after.orders[0].orderId, effectId: after.operations[0].id, comparedRows: kept(settled, after), verdict: report.verdict, before: summary(then), after: summary(after),
    timeline: timeline(after, names(b), [
      { at: heldAt, text: "The first worker freezes with the answer in its hands", pid: first.pid, mark: "process_frozen" },
      { at: wokenAt, text: "The first worker wakes up and reports its answer", pid: first.pid, mark: "start" },
      { at: Date.parse(ignored.time), text: "Its answer is ignored, because the job has a new owner", pid: first.pid, mark: "refused" }]),
  };
}

/** F24: the provider refuses to work until the tries are used up. */
export async function outage(stack, { whileOpen } = {}) {
  const b = await buyers(stack.origin, "payments");
  await scenario(stack, b, 0, "capture_outage");
  await stack.start("worker");
  const paying = await b.buy(0, "outage");
  await b.hold(1, "rival-hold");
  const stuck = await b.settled(paying.checkoutId);
  expect(stuck.status === "confirmed" && stuck.settlement === "unresolved", JSON.stringify(stuck));
  const then = await facts(stack, b.run);
  const failing = await verified(stack, b.run, "INCOMPLETE");
  expect(failing.checks.filter((c) => !c.ok).map((c) => c.id).join() === "I4", JSON.stringify(failing.checks));
  await whileOpen?.(b.run);
  const reconciledAt = Date.now();
  const { stdout } = await run(bin("worker"), ["-reconcile", b.run], { env: { ...process.env, ...stack.workerEnv() }, capture: true });
  expect(stdout.includes("payments to try again: 1"), stdout);
  const closed = await b.settled(paying.checkoutId);
  expect(closed.settlement === "captured" && closed.orderId === stuck.orderId, JSON.stringify([stuck, closed]));
  const after = await facts(stack, b.run);
  const operation = `${paying.checkoutId}:capture`;
  const refusals = after.requests.filter((r) => r.handling === "unavailable");
  expect(refusals.length === 12 && refusals.every((r) => r.operation === operation), JSON.stringify(after.requests));
  const report = await verified(stack, b.run);
  await stack.stop("worker");
  const all = timeline(after, names(b), [
    ...refusals.map((r, i) => ({ at: r.at, text: `The payment service answers with an error, try ${i + 1} of 12`, operation, mark: "error_returned" })),
    { at: refusals.at(-1).at + 0.5, text: "The tries are used up. The payment is shown as unresolved and the check fails", mark: "refused" },
    { at: reconciledAt, text: "Somebody asks for a new round with the same payment key", mark: "start" }]);
  // Twelve near-identical rows teach nothing, so the middle ones are left out and counted.
  const isTry = (s) => s.operation === operation && (s.mark === "error_returned" || (s.attempt > 1 && s.attempt <= 12));
  const tries = all.filter(isTry);
  const story = all.filter((s) => !isTry(s) || s === tries[0] || s === tries.at(-1));
  return {
    run: b.run, operation, tries: refusals.length, hiddenTimelineRows: all.length - story.length, checkWhileUnresolved: { verdict: failing.verdict, detail: failing.checks.find((c) => c.id === "I4").detail },
    attempts: after.attempts.filter((a) => a.operation === operation).map(({ attempt, worker, pid }) => ({ attempt, worker, pid })),
    orderId: closed.orderId, effectId: closed.effectId, comparedRows: kept(then, after), verdict: report.verdict, before: summary(then), after: summary(after), timeline: story,
  };
}

/** The buyer's connection drops after the checkout is stored. Nothing else goes wrong. */
export async function lostReply(stack) {
  const b = await buyers(stack.origin);
  const held = await b.hold(0, "unheard-hold");
  const from = Date.now();
  await b.checkoutUnheard(0, "unheard-pay", held.body.holdId);
  const cutAt = Date.now();
  const then = await facts(stack, b.run);
  const retry = await b.checkout(0, "unheard-pay", held.body.holdId);
  const askedAt = Date.now();
  expect(retry.status === 202 && retry.replayed, JSON.stringify(retry));
  await b.hold(1, "rival-hold");
  await stack.start("worker");
  const v = await b.settled(retry.body.checkoutId);
  const mine = await b.order(0);
  expect(v.status === "confirmed" && mine.body.orderId === v.orderId, JSON.stringify([v, mine.body]));
  const after = await facts(stack, b.run);
  const report = await verified(stack, b.run);
  expect(report.payments.captures === 1 && report.payments.authorizations === 1 && after.changes.filter((c) => c.kind === "checkout.started").length === 1, JSON.stringify(report.payments));
  await stack.stop("worker");
  return {
    run: b.run, checkoutId: v.checkoutId, orderId: v.orderId, effectId: v.effectId, comparedRows: kept(then, after), verdict: report.verdict, before: summary(then), after: summary(after),
    timeline: timeline(after, names(b), [
      { at: Math.max(cutAt, from), text: "Mara's connection drops before the answer arrives", mark: "connection_cut" },
      { at: askedAt, text: "Mara asks again with the same key and gets the same checkout", ref: v.checkoutId, mark: "start" }]),
  };
}

const tables = {
  RUSH_VERIFY_DATABASE_URL: ["runs", "seats", "reservations", "checkouts", "orders", "receipt_ledger", "jobs", "payment_answers", "job_attempts", "domain_events", "commands"],
  RUSH_PROVIDER_VERIFY_DATABASE_URL: ["operations", "authorizations", "settlements", "attempts"],
};
/** Row count and digest of every table that matters, in both databases. */
export async function digests(stack) {
  const env = stack.toolEnv(), out = {};
  for (const [url, names] of Object.entries(tables)) {
    const rows = await query(env[url], names.map((t) => `SELECT '${t}', count(*), md5(coalesce(string_agg(x::text, E'\\n' ORDER BY x::text), '')) FROM ${t} x`).join(" UNION ALL "));
    for (const row of rows.split(/\r?\n/)) { const [t, n, md5] = row.split("|"); out[t] = `${n} rows, ${md5}`; }
  }
  return out;
}

/** F14: the booking service ends after a sale, once politely and once by a kill together with its database. */
export async function restartApi(stack) {
  const b = await buyers(stack.origin);
  await stack.start("worker");
  const paying = await b.buy(0, "restart");
  await b.hold(1, "rival-hold");
  const v = await b.settled(paying.checkoutId);
  await stack.stop("worker");
  const then = await facts(stack, b.run), before = await digests(stack);
  const same = async (how) => {
    const now = await digests(stack);
    expect(JSON.stringify(now) === JSON.stringify(before), `${how}: ${JSON.stringify([before, now])}`);
    const [mine, seat, retry] = [await b.order(0), await b.seat(), await b.checkout(0, "restart-pay", v.holdId)];
    expect(mine.body.orderId === v.orderId && seat.orderId === v.orderId && seat.state === "CONFIRMED", `${how}: ${JSON.stringify([mine.body, seat])}`);
    expect(retry.replayed && retry.body.checkoutId === v.checkoutId, `${how}: ${JSON.stringify(retry)}`);
  };
  await stack.stop("api");
  await stack.start("api");
  await same("clean restart");
  const kill = await stack.prepareCrash("api");
  const killedAt = Date.now(), pid = await kill();
  await stack.stopPostgres("immediate");
  const crashedAt = Date.now();
  await stack.startPostgres();
  const databaseAt = Date.now();
  await stack.start("api");
  const backAt = Date.now(), replacement = Number(readFileSync(stack.service("api").pidFile, "utf8"));
  await same("kill");
  const checkedAt = Date.now();
  const after = await facts(stack, b.run);
  const report = await verified(stack, b.run);
  return {
    run: b.run, killedProcess: pid, replacementProcess: replacement, restartDelayMs: backAt - killedAt, orderId: v.orderId, effectId: v.effectId,
    comparedTables: Object.keys(before).length, digests: before, comparedRows: kept(then, after), verdict: report.verdict, before: summary(then), after: summary(after),
    timeline: timeline(after, names(b), [
      { at: killedAt, text: "The booking service is killed", pid, mark: "process_killed" },
      { at: crashedAt, text: "Its database is stopped without a clean shutdown", mark: "process_killed" },
      { at: databaseAt, text: "The database is back and has repaired itself from its log", mark: "start" },
      { at: backAt, text: "A new booking service starts", pid: replacement, mark: "start" },
      { at: checkedAt, text: "Mara asks for her order and gets the same one", ref: v.orderId }]),
  };
}

/** The chosen stories in the form the page and the command line show them. */
export function recording(found, about) {
  const pick = (boundary, work) => found[boundary]?.find((c) => c.work === work);
  const seconds = (n) => `${(n / 1000).toFixed(1)} s`;
  const before = pick("leased", "authorize"), after = pick("answered", "capture"), half = pick("uncommitted", "authorize");
  const { sleeper: old, outage: down, lostReply: lost, restartApi: api } = found;
  const cases = [ // each only if it was run
    { scenario: "F13", how: "process_killed", title: "The worker dies right after the money is taken",
      happens: "A background program collects Mara's payment. It is killed before it can write down that it did.",
      outcome: `The next worker asked the payment service what had happened instead of paying again. Same payment, same order, done ${seconds(after?.finishedAfterKillMs)} after the crash.`, ...after },
    { scenario: "F12", how: "process_killed", title: "The worker dies before it asks for the money",
      happens: "The worker has just picked up Mara's payment when it is killed. Nobody has contacted the payment service.",
      outcome: `The job was only lent to the dead worker. When that ran out, a new worker took it and Mara had her order ${seconds(before?.finishedAfterKillMs)} after the crash.`, ...before },
    { scenario: "Half-written", how: "process_killed", title: "The worker dies while saving the sale",
      happens: "Order, receipt and seat are written but not yet saved when the worker is killed.",
      outcome: "The database threw the half-written sale away. The next worker wrote it again, once and complete.", ...half },
    { scenario: "F14", how: "process_killed", title: "The booking service crashes after the sale",
      happens: "Mara has her order. Then the booking service is killed and its database is stopped without a clean shutdown.",
      outcome: `After the restart every row in ${api?.comparedTables} tables was the same. Mara asked for her order and got the same one.`, ...api },
    { scenario: "F23", how: "process_frozen", title: "An old worker wakes up too late",
      happens: "A worker freezes with the answer in its hands. Another worker finishes the job. Then the first one wakes up.",
      outcome: "The database saw that the job had a new owner and ignored the old answer. Nothing changed.", ...old },
    { scenario: "F24", how: "error_returned", title: "The payment service keeps failing",
      happens: `Mara's payment is approved, but collecting the money fails ${down?.tries} times in a row.`,
      outcome: "Mara kept her seat, and the payment was shown as unresolved, not as done. After one manual restart of that payment the money was collected once.", ...down },
    { scenario: "F06", how: "connection_cut", title: "Mara's connection drops",
      happens: "Mara pays, and her connection drops before the answer reaches her.",
      outcome: "She asked again with the same key and got the same checkout. She paid once.", ...lost },
  ].filter((c) => c.run);
  return { schema: 1, kind: "rush.recovery", source: "measured", ...about, means, cases };
}

export function explain(c) {
  const line = (s) => `${String(s.atMs).padStart(7)} ms  ${s.text}${s.attempt ? `, attempt ${s.attempt}` : ""}${s.pid ? ` [process ${s.pid}]` : ""}${s.ref ? `  ${s.ref}` : ""}`;
  return [c.title, c.happens, means[c.how], "", ...c.timeline.map(line), "", c.outcome,
    `Order ${c.orderId}. Stored rows compared before and after: ${c.comparedRows}. Separate check: ${c.verdict}.`].join("\n");
}

/** Both stacks the stories need. The short lease only saves waiting, and is recorded as such. */
export const shortSettings = { RUSH_WORKER_LEASE_MS: "3000", RUSH_WORKER_RETRY_CAP_MS: "250" };
export async function startFor(stack, { callbacks }) {
  await stack.startPostgres();
  await stack.migrate();
  await Promise.all([stack.start("api"), stack.start("provider", callbacks ? {} : { env: { RUSH_CALLBACK_URL: "" } })]);
}
