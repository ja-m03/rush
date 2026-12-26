// Runs one strategy, checks it with separate programs and writes the evidence.
import { mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { audience, checked, explainChecks } from "./audience.mjs";
import { drill, scenario } from "./client.mjs";
import { bin, expect, get, pgExe, root, run, sleep } from "./lib.mjs";
import { Spectator } from "./spectator.mjs";

const checker = join(root, "scripts", "check_receipts.py");

/** An expected violation: the recording is valid only if every checker fails it. */
export async function recordBaseline(stack, dir) {
  const env = stack.toolEnv();
  mkdirSync(dir, { recursive: true });
  const { stdout: story } = await run(bin("baseline"), ["duel", "-out", dir], { env, capture: true });
  writeFileSync(join(dir, "explanation.txt"), story);
  const runId = /run (run_\w+)/.exec(story)[1];
  const [offline, ledger, python] = await Promise.all([
    run(bin("verify"), ["trace", join(dir, "trace.json")], { capture: true, allow: [0, 1, 2] }),
    run(bin("verify"), ["baseline", runId], { env, capture: true, allow: [0, 1, 2] }),
    run("python", ["-I", checker, join(dir, "receipts.json")], { capture: true, allow: [0, 1, 2] }),
  ]);
  const report = JSON.parse(ledger.stdout), replay = JSON.parse(offline.stdout), second = JSON.parse(python.stdout);
  for (const [name, result, verdict] of [["ledger query", ledger, report.verdict], ["recording check", offline, replay.verdict], ["receipt script", python, second.verdict]])
    expect(result.code === 1 && verdict === "OVERSOLD", `${name}: exit ${result.code}, verdict ${verdict}, wanted a detected oversell`);
  expect(report.conflictingRefs.join() === replay.conflictingRefs.join(), "the two checks name different receipts");
  writeFileSync(join(dir, "report.json"), JSON.stringify({ ...report, expected: "OVERSOLD", crossChecks: [
    { name: "recording check", exitCode: offline.code, verdict: replay.verdict, checks: replay.checks },
    { name: "receipt script", exitCode: python.code, verdict: second.verdict },
  ] }, null, 2) + "\n");
  await sealed(dir, "duel-baseline");
  return { runId, orders: report.conflictingRefs, seatCountAlone: report.seatCountAlone };
}

/** A protected duel through the running API. The verifier runs as a separate process. */
export async function recordProtected(stack, dir) {
  const env = stack.toolEnv();
  mkdirSync(dir, { recursive: true });
  const { stdout: story } = await run(bin("sim"), ["-url", stack.origin, "-preset", "duel", "-out", dir], { capture: true });
  writeFileSync(join(dir, "explanation.txt"), story);
  const [{ code, stdout }, python] = await Promise.all([
    run(bin("verify"), ["protected", join(dir, "trace.json")], { env, capture: true, allow: [0, 1, 2] }),
    run("python", ["-I", checker, join(dir, "receipts.json")], { capture: true, allow: [0, 1, 2] }),
  ]);
  const report = JSON.parse(stdout), second = JSON.parse(python.stdout);
  expect(code === 0 && report.verdict === "ONE_WINNER" && report.distinctRefs === 1 && report.payments.captures === 1, `exit ${code}, verdict ${report.verdict}`);
  expect(python.code === 0 && second.verdict === "ONE_OBSERVED_WINNER" && second.distinctOrders === 1, `receipt script: exit ${python.code}, verdict ${second.verdict}`);
  writeFileSync(join(dir, "report.json"), JSON.stringify({ ...report, expected: "ONE_WINNER", crossChecks: [
    { name: "receipt script", exitCode: python.code, verdict: second.verdict },
  ] }, null, 2) + "\n");
  await sealed(dir, "duel-protected");
  const { issued } = JSON.parse(readFileSync(join(dir, "trace.json"), "utf8"));
  return { runId: report.runId, orders: issued.map((i) => i.ref), captures: report.payments.captures };
}

/** The waiting room as text: a dot is 50 ms in line, a block is 50 ms of shopping. */
export function explainRoom(t) {
  const names = Object.fromEntries(t.buyers.map((b) => [b.buyerId, b.name])), cell = 50_000;
  const ended = { LEFT: "left", LAPSED: "ran out of time", SERVED: "bought", SOLD_OUT: "sold out" };
  const rows = t.tickets.map((x) => {
    const sale = t.sales.find((s) => s.buyerId === x.buyerId);
    const line = Array.from({ length: Math.ceil(t.endUs / cell) }, (_, i) => {
      const at = (i + 0.5) * cell;
      return at < x.joinedUs || at >= x.closedUs ? " " : x.calledUs !== undefined && at >= x.calledUs ? "#" : ".";
    }).join("");
    return `${String(x.ticket).padStart(3)} ${names[x.buyerId].padEnd(6)} |${line}| ${sale ? `got ${sale.seatId}, ${sale.orderId}` : ended[x.state]}`;
  });
  const said = { "line.full": "was told the line is full", "jump.refused": "went straight for a seat and was refused", "sold_out.at_door": "came after the last seat was sold" };
  return [`${t.buyers.length} people, ${t.seats.length} seats, ${t.slots} may shop at a time, run ${t.runId}`,
    `One character is ${cell / 1000} ms. "." is waiting, "#" is shopping. Measured, with synthetic buyers and payments.`, "", ...rows, "",
    ...t.moments.map((m) => `${String(Math.round(m.atUs / 1000)).padStart(6)} ms  ${names[m.buyerId]} ${said[m.kind]}`)].join("\n") + "\n";
}

/** Opens the doors through the running API. The verifier runs as a separate process. */
export async function recordRoom(stack, dir) {
  const { trace } = await scenario(stack.origin, "waiting-room");
  const { code, stdout } = await run(bin("verify"), ["run", trace.runId], { env: stack.toolEnv(), capture: true, allow: [0, 1, 2] });
  const report = JSON.parse(stdout), line = report.checks.find((c) => c.id === "LINE");
  expect(code === 0 && report.verdict === "ONE_WINNER" && line?.ok, `exit ${code}, verdict ${report.verdict}, ${JSON.stringify(line)}`);
  // On a very slow machine the turn can come before the attempt. True, but not the story the page tells.
  expect(trace.moments.some((m) => m.kind === "jump.refused"), "nobody was refused for jumping the line, record again on a quieter machine");
  mkdirSync(dir, { recursive: true });
  writeFileSync(join(dir, "trace.json"), JSON.stringify(trace, null, 1) + "\n");
  writeFileSync(join(dir, "report.json"), JSON.stringify({ ...report, expected: "ONE_WINNER" }, null, 2) + "\n");
  writeFileSync(join(dir, "explanation.txt"), explainRoom(trace));
  await sealed(dir, "waiting-room");
  return { trace, line: line.detail };
}

/** An experiment as text. */
export const explainDrill = (d) => [...d.steps.map((s) => `${s.atMs.toFixed(1).padStart(8)} ms  ${s.by.padEnd(10)} ${s.text}${s.pid ? ` [process ${s.pid}]` : ""}${s.ref ? `  ${s.ref}` : ""}`), "",
  ...(d.stopped ? ["Stopped early. What had begun was finished or given back."] : d.promises.map((p) => `${p.ok ? "kept  " : "BROKEN"}  ${p.label}: ${p.found}`))].join("\n") + "\n";

/** One experiment of the page through the running API. The verifier runs as a separate process. */
export async function recordDrill(stack, name, dir) {
  const { trace } = await drill(stack.origin, name);
  const { code, stdout } = await run(bin("verify"), ["run", trace.runId], { env: stack.toolEnv(), capture: true, allow: [0, 1, 2] });
  const report = JSON.parse(stdout);
  expect(!trace.stopped && trace.promises.length > 2 && trace.promises.every((p) => p.ok), `${name}\n${explainDrill(trace)}`);
  expect(code === 0 && report.verdict === "ONE_WINNER", `${name}: exit ${code}, verdict ${report.verdict}\n${explainChecks(report)}`);
  mkdirSync(dir, { recursive: true });
  writeFileSync(join(dir, "trace.json"), JSON.stringify(trace) + "\n");
  writeFileSync(join(dir, "report.json"), JSON.stringify({ ...report, expected: "ONE_WINNER" }, null, 2) + "\n");
  writeFileSync(join(dir, "explanation.txt"), `${explainDrill(trace)}\nChecked separately: ${explainChecks(report)}`);
  await sealed(dir, `drills/${name}`);
  return { run: trace.runId, tookMs: trace.tookMs, promises: trace.promises.map((p) => `${p.label}: ${p.found}`), tookPart: trace.parts.filter((p) => p.count).map((p) => p.id) };
}

const failed = (report) => report.checks.filter((c) => !c.ok).map((c) => c.id);

/** Asks the separate check whether spectators were shown what was booked. It may
 *  be too early for that, so it is asked again for a while. */
export async function shown(stack, runId) {
  for (const until = Date.now() + 15_000; ; await sleep(200)) {
    const { code, stdout } = await run(bin("verify"), ["stream", runId], { env: stack.toolEnv(), capture: true, allow: [0, 2] });
    const report = JSON.parse(stdout);
    if (code === 0) return report;
    expect(Date.now() < until, `spectators see something else\n${explainChecks(report)}`);
  }
}

/** Waits until no seat is held or being paid for. */
async function quiet(stack, runId) {
  for (const until = Date.now() + 15_000; ; await sleep(100)) {
    const { body } = await get(`${stack.origin}/v1/runs/${runId}`);
    if (!body.held && !body.paymentPending) return;
    expect(Date.now() < until, `still open after 15 seconds: ${JSON.stringify(body)}`);
  }
}

/** Writes a crowd as a recording, read from the databases once the run is quiet,
 *  and compares it with what a spectator received over the network. */
async function publish(stack, { journal, dir }, name, to, expected, all) {
  await quiet(stack, journal.runId);
  const booked = await shown(stack, journal.runId);
  if (!all) {
    all = await new Spectator(stack.origin, journal.runId).begin({ fromNothing: true });
    await all.watch((s) => s.cursor >= Number(booked.cursor));
  }
  const { code, stdout, stderr } = await run(bin("export"), ["run", journal.runId, "-out", to, "-name", name, "-journal", join(dir, "journal.json"), "-expect", expected, "-replace"], { env: stack.toolEnv(), capture: true, allow: [0, 2] });
  expect(code === 0, `${name}: ${stderr}`);
  const index = JSON.parse(stdout), read = (path) => JSON.parse(readFileSync(join(to, path), "utf8"));
  const changes = index.stream.chunks.flatMap((c) => read(c.path).events);
  expect(all.digest() === booked.digest && index.stream.digest === booked.digest, `received ${all.digest()}, booked ${booked.digest}, exported ${index.stream.digest}`);
  const told = (events) => JSON.stringify(events.map((e) => [e.cursor, e.eventId, e.kind, e.seatId, e.buyer, e.version, e.holdId, e.causeId ?? "", e.elapsedMs, Date.parse(e.decidedAt), Date.parse(e.visibleAt)]));
  expect(told(all.events) === told(changes), "a spectator received other changes than were exported");
  const sum = { rows: 0, attempts: 0, repeated: 0, receipts: 0, payments: 0 };
  for (const { path } of index.files.filter((f) => f.path.startsWith("seats/"))) {
    sum.rows++;
    for (const s of Object.values(read(path).seats)) { sum.attempts += s.attempts.length; sum.repeated += s.attempts.reduce((n, a) => n + a.replays, 0); sum.receipts += s.receipts.length; sum.payments += s.payments.length; }
  }
  return { changes: changes.length, parts: index.stream.chunks.length, files: index.files.length, bytes: index.files.reduce((n, f) => n + f.bytes, 0), digest: booked.digest, seats: sum };
}

/** A trace and its report become a recording. Refused if they contradict each other. */
async function sealed(dir, name) {
  const { code, stderr } = await run(bin("export"), ["seal", dir, "-name", name], { capture: true, allow: [0, 2] });
  expect(code === 0, `${name}: ${stderr}`);
}

/** The mixed crowd, compared buyer by buyer by a separate process. */
export async function recordCrowd(stack, dir) {
  const r = await audience(stack, "smoke");
  expect(r.code === 0 && r.verified === 0 && r.report.verdict === "ONE_WINNER", `exit ${r.code} and ${r.verified}\n${explainChecks(r.report)}`);
  const missing = ["booked", "seats_gone", "browsed", "hold_ran_out", "declined"].filter((o) => !r.journal.totals.outcomes[o]);
  expect(!missing.length, `nobody ended as ${missing}`);
  const stream = await publish(stack, r, "audience-smoke", dir, "ONE_WINNER");
  return { run: r.journal.runId, stream, totals: r.journal.totals, traffic: r.journal.traffic };
}

/** 1,500 buyers for all 1,000 seats. It keeps the computer busy for half a minute. */
export async function recordShow(stack, dir) {
  // Its log is longer than a late spectator may catch up on, so one is there from the start.
  let end = Infinity;
  const watching = newRun(stack, "show").then((id) => new Spectator(stack.origin, id).begin({ fromNothing: true })).then((s) => s.stay(() => s.cursor >= end));
  watching.catch(() => {}); // reported below
  const r = await audience(stack, "show", { heavy: true });
  expect(r.code === 0 && r.verified === 0 && r.report.verdict === "ONE_WINNER", `exit ${r.code} and ${r.verified}\n${explainChecks(r.report)}`);
  await quiet(stack, r.journal.runId);
  const { cursor } = await shown(stack, r.journal.runId);
  end = Number(cursor);
  const stream = await publish(stack, r, "audience-show", dir, "ONE_WINNER", await watching);
  return { run: r.journal.runId, stream, totals: r.journal.totals, traffic: r.journal.traffic };
}

/** The next run of a preset, as soon as it exists. */
async function newRun(stack, preset) {
  const newest = async () => (await run(pgExe("psql"), ["-XAtqc", `SELECT run_id FROM runs WHERE profile = '${preset}' ORDER BY created_at DESC LIMIT 1`, stack.toolEnv().RUSH_VERIFY_DATABASE_URL], { capture: true })).stdout.trim();
  for (const before = await newest(), until = Date.now() + 20_000; Date.now() < until; await sleep(100)) {
    const id = await newest();
    if (id !== before) return id;
  }
  throw new Error(`no ${preset} was started`);
}

/** The same crowd, ended by the kill switch in the middle. Its verdict has to say so. */
export async function recordStoppedCrowd(stack, dir, afterMs = 2500) {
  const flag = join(stack.dir, "stop-the-crowd");
  rmSync(flag, { force: true });
  const timer = setTimeout(() => writeFileSync(flag, ""), afterMs);
  const r = await audience(stack, "smoke", { dir: join(stack.dir, "audience", "stopped"), stopFile: flag }).finally(() => clearTimeout(timer));
  const { stopped, totals } = r.journal;
  expect(r.code === 3 && r.verified === 2 && r.report.verdict === "INCOMPLETE" && failed(r.report).includes("I8"), `exit ${r.code} and ${r.verified}\n${explainChecks(r.report)}`);
  expect(stopped?.reason === "stopped" && stopped.neverStarted > 0 && stopped.interrupted > 0 && stopped.waiting + stopped.shopping > 0, `nothing was outstanding: ${JSON.stringify(stopped)}`);
  expect(totals.planned === totals.started + totals.neverStarted + totals.dropped && totals.started === totals.finished + totals.interrupted && !totals.outcomes.failed, JSON.stringify(totals));
  // Holds and payments end by themselves soon after. Only the lost buyers stay lost.
  let later;
  for (const until = Date.now() + 20_000; ; await new Promise((ok) => setTimeout(ok, 250))) {
    later = (await checked(stack, join(r.dir, "journal.json"))).report;
    if (!failed(later).includes("DRAINED")) break;
    expect(Date.now() < until, `still open after 20 seconds\n${explainChecks(later)}`);
  }
  expect(later.verdict === "INCOMPLETE" && failed(later).join() === "I8", explainChecks(later));
  const stream = await publish(stack, r, "audience-stopped", dir, "INCOMPLETE");
  return { run: r.journal.runId, stream, stopped, totals, first: failed(r.report), afterTheDrain: failed(later) };
}
