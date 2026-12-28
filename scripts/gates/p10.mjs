import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { Instance } from "../instance.mjs";
import { integration } from "../integration.mjs";
import { bin, build, expect, gate, get, pgExe, root, run, sleep } from "../lib.mjs";
import { mutate } from "../mutate.mjs";
import { shown } from "../record.mjs";
import { shortSettings } from "../recovery.mjs";
import { Spectator } from "../spectator.mjs";
import { livePage, recordedPage } from "../web.mjs";

const tests = {
  "F16 disconnect, gaps, old events": ["TestF16SpectatorsResumeWithoutAGap", "TestSpectatorsAreToldWhenTheServiceStops"],
  "F17 slow spectators": ["TestF17SpectatorWhoStopsReading", "TestQueuesAreShortAndLateArrivalsMissNothing"],
  "F22 commits out of order": ["TestF22LowerEventCommitsAfterAHigherOne", "TestLaterChangeOfASeatWaitsForTheEarlierOne"],
  "counted once": ["TestRepeatedEventsAreCountedOnce", "TestWhoIsAheadOfTheRoomGetsNothingTwice", "TestVerifierNoticesDamagedLogs"],
  "the sale does not wait": ["TestStuckProjectorDoesNotHoldUpTheSale", "TestLongSaleCostsNoMoreThanAShortOne"],
  "who may listen": ["TestStreamRefusals", "TestContractMatchesRoutes"],
};
const WATCHING = 100;

/** Sends the page's crowd the way the page does, and resolves to its run as soon as there is one. */
async function sendCrowd(stack) {
  const session = await fetch(`${stack.origin}/local/session`, { method: "POST" });
  const cookie = session.headers.getSetCookie().map((c) => c.split(";")[0]).join("; ");
  const sent = await fetch(`${stack.origin}/local/audience`, { method: "POST", headers: { cookie, "content-type": "application/json" }, body: '{"preset":"smoke"}' });
  expect(sent.status === 202, `the crowd was refused: ${await sent.text()}`);
  for (const until = Date.now() + 10_000; Date.now() < until; await sleep(20)) {
    const { body } = await get(`${stack.origin}/local/audience`);
    if (body.runId) return body.runId;
  }
  throw new Error("the crowd never started");
}

const until = async (what, ok, ms = 20_000) => {
  for (const end = Date.now() + ms; !(await ok()); await sleep(20)) expect(Date.now() < end, `${what}: not within ${ms} ms`);
};

/** One sale, and everything that can happen to those who only watch it. */
async function show(stack) {
  const { origin } = stack, runId = await sendCrowd(stack);
  const all = await Promise.all(Array.from({ length: WATCHING }, () => new Spectator(origin, runId).begin()));
  let over = false;
  const done = (s) => over && s.cursor >= over;
  const steady = all.map((s) => s.stay(done));
  steady.forEach((p) => p.catch(() => {})); // reported below

  // One leaves in the middle and comes back later, two are cut off again and again.
  const leaver = await new Spectator(origin, runId).begin();
  const away = (async () => {
    const watching = leaver.watch();
    await until("the show begins", () => leaver.cursor >= 30);
    leaver.leave();
    await watching;
    const left = leaver.cursor;
    await sleep(1500);
    const missed = Number((await get(`${origin}/v1/runs/${runId}/snapshot`)).body.cursor) - left;
    await leaver.stay(done);
    return { leftAfter: left, missedWhileAway: missed };
  })();
  away.catch(() => {});
  const nervous = await new Spectator(origin, runId).begin();
  const often = (async () => { while (!done(nervous)) { let n = 0; await nervous.watch((s) => done(s) || ++n > 8); } })();
  often.catch(() => {});

  // The worker writes the log. It is killed, the sale goes on, another continues.
  await until("half the show", () => all[0].cursor >= 100);
  await (await stack.prepareCrash("worker"))();
  const before = Number((await get(`${origin}/v1/runs/${runId}/snapshot`)).body.cursor);
  await until("claims while nobody writes the log", async () => (await get(`${origin}/local/stream`)).body.waiting >= 5, 5000);
  const { waiting, watching } = (await get(`${origin}/local/stream`)).body;
  expect(watching >= WATCHING, `only ${watching} are watching`);
  const during = Number((await get(`${origin}/v1/runs/${runId}/snapshot`)).body.cursor);
  expect(during === before, `the log went from ${before} to ${during} without its writer`);
  await stack.start("worker");

  await until("the end of the run", async () => ["done", "failed"].includes((await get(`${origin}/local/audience`)).body.state), 40_000);
  const { body: judged } = await get(`${origin}/v1/runs/${runId}/report`);
  expect(judged.report?.verdict === "ONE_WINNER", JSON.stringify(judged.report ?? (await get(`${origin}/local/audience`)).body, null, 2));
  await until("open holds and payments end", async () => { const { body } = await get(`${origin}/v1/runs/${runId}`); return !body.held && !body.paymentPending; });
  const booked = await shown(stack, runId);
  over = Number(booked.cursor);
  await Promise.all([...steady, away, often]);
  const everybody = [...all, leaver, nervous];
  for (const s of everybody) expect(s.digest() === booked.digest && s.cursor === over && s.resyncs === 0, `a spectator ends at ${s.cursor} with ${s.digest()}, booked is ${over} with ${booked.digest}`);
  const late = await new Spectator(origin, runId).begin({ fromNothing: true });
  await late.watch(done);
  expect(late.digest() === booked.digest && new Set(late.events.map((e) => e.eventId)).size === over, "the whole log does not lead to the booked seats");
  return {
    runId, events: over, digest: booked.digest, spectators: everybody.length, leaver: await away, connectionsOfTheNervousOne: nervous.connections,
    projectorKilledAt: before, changesThatWaitedForTheNextOne: waiting, bookedReadableMs: booked.visible, overtaken: booked.overtaken,
    lagOfTheFirstSpectator: all[0].lag(), service: (await get(`${origin}/local/stream`)).body,
  };
}

/** Puts every event of a finished run into the outbox a second and third time. */
async function repeat(stack, runId) {
  const view = async () => { const { cursor, counts, digest } = (await get(`${stack.origin}/v1/runs/${runId}/snapshot`)).body; return JSON.stringify({ cursor, counts, digest }); };
  const before = await view();
  const { stdout } = await run(pgExe("psql"), ["-XAtq", "-v", "ON_ERROR_STOP=1", "-c", `INSERT INTO event_outbox (run_id, event_id) SELECT run_id, event_id FROM domain_events, generate_series(1, 2) WHERE run_id = '${runId}' RETURNING 1`, stack.toolEnv().RUSH_OWNER_DATABASE_URL], { capture: true });
  const again = stdout.trim().split("\n").length;
  await until("the repeated events are taken away", async () => (await get(`${stack.origin}/local/stream`)).body.waiting === 0);
  const after = await view();
  expect(before === after, `${before} became ${after}`);
  await shown(stack, runId);
  return { eventsRepeated: again, unchanged: JSON.parse(after) };
}

/** The service is restarted under a spectator, who carries on from where they were. */
async function restart(stack, runId) {
  const s = await new Spectator(stack.origin, runId).begin();
  const said = s.watch();
  await until("connected", () => s.open);
  await stack.stop("api");
  const code = await said;
  expect(code === 1012, `the connection ended with ${code} instead of "service restart"`);
  await stack.start("api");
  const next = await sendCrowd(stack); // a new sale, watched by a new connection
  const other = await new Spectator(stack.origin, next).begin();
  await other.watch(() => other.cursor >= 40);
  let beats = 0;
  await s.watch(() => ++beats > 1);
  expect(s.cursor > 0 && s.resyncs === 0 && s.known === 0, "the old run was sent again");
  // Killed without a word this time, in the middle of that sale.
  const broken = other.watch();
  await until("connected", () => other.open);
  await (await stack.prepareCrash("api"))();
  const how = await broken, at = other.cursor;
  await stack.start("api");
  await until("what was open has ended", async () => { const { body } = await get(`${stack.origin}/v1/runs/${next}`); return !body.held && !body.paymentPending; }, 30_000);
  const booked = await shown(stack, next);
  await other.stay((x) => x.cursor >= Number(booked.cursor));
  expect(other.digest() === booked.digest && other.resyncs === 0, "the spectator of the interrupted sale has other seats than were booked");
  return { stopped: code, killed: how, resumedAt: at, endedAt: other.cursor, digest: booked.digest };
}

export default async function p10() {
  let stack;
  try {
    return await gate("P10 the event stream", join(root, "evidence", "gates", "p10.json"), async (step) => {
      stack = await Instance.disposable("p10", shortSettings, { cache: true });
      await step("build, and start an empty stack", async () => {
        await Promise.all([build(), stack.startPostgres()]);
        await stack.migrate();
        await stack.startAll();
      });
      const { runId } = await step(`${WATCHING + 2} spectators of one sale: some leave, the projector is killed, all end with the booked seats`, () => show(stack));
      await step("events that come again change nothing", () => repeat(stack, runId));
      await step("the service stops, and is killed in mid-show: spectators resume", () => restart(stack, runId));
      await step("unit tests of the page's reducer and connection", async () => {
        const { stdout } = await run(process.execPath, [join(root, "web", "node_modules", "vitest", "vitest.mjs"), "run", "tests/stream.test.ts"], { cwd: join(root, "web"), capture: true, env: { NO_COLOR: "1" } });
        return stdout.match(/Tests .*/)[0].replace(/\s+/g, " ");
      });
      await step("browser: recorded, then live with a lost message, an old one and a broken line", async () => {
        const recorded = await recordedPage("crowd");
        process.env.RUSH_SHOTS = join(root, "docs", "images");
        try { return [recorded, await livePage(stack.origin, "crowd.live")].flat(); } finally { delete process.env.RUSH_SHOTS; }
      });
      await step("Go tests on real PostgreSQL with the race detector", async () => {
        const { raceDetector, output } = await integration({ verbose: true, capture: true, packages: ["events", "httpapi", "httpkit", "store", "verify"].map((p) => `./internal/${p}`) });
        const logs = join(Instance.test().dir, "logs");
        mkdirSync(logs, { recursive: true });
        writeFileSync(join(logs, "p10.log"), output);
        for (const name of Object.values(tests).flat()) expect(output.includes(`--- PASS: ${name} `), `${name} did not run`);
        return { raceDetector, tests };
      });
      await step("thirteen sabotaged versions are each caught", async () => {
        const results = await mutate("p10");
        expect(results.length === 13 && results.every((r) => r.caught), JSON.stringify(results, null, 2));
        return results;
      });
    });
  } finally { await stack?.destroy(); }
}
