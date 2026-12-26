import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { explainMeasurement, loseCache, loseDispatcher, measure, rush, sellOut, twoCrowds } from "../crowd.mjs";
import { Instance } from "../instance.mjs";
import { integration } from "../integration.mjs";
import { bin, build, expect, gate, get, machine, revision, root, run } from "../lib.mjs";
import { mutate } from "../mutate.mjs";
import { recordRoom } from "../record.mjs";
import { recordedPage } from "../web.mjs";

const tests = {
  F15: ["TestF15PositionsSurviveLosingTheCache", "TestF15UnreachableCacheIsReportedAndIgnored"],
  F18: ["TestF18FullLineRefusesTheRest", "TestF18StuckLineDoesNotStopTheSale", "TestAdmissionRateIsBounded"],
  F19: ["TestF19LinesOfDifferentRunsStayApart", "TestF19CachesOfDifferentInstancesStayApart", "TestF19RunsDoNotInterfere"],
  order: ["TestLineIsServedInTicketOrder", "TestNobodyClaimsBeforeTheirTurn", "TestDispatcherRestart"],
  retries: ["TestJoiningTwiceKeepsThePlace"],
  "abandonment and cancellation": ["TestGrantEndsOnTimeAndTakesNothingAway"],
  sellout: ["TestSelloutEndsTheLine", "TestWaitingRoomScenario"],
  database: ["TestDatabaseRefusesWhatTheLineShouldNeverTry"],
  verifier: ["TestVerifierNoticesDamagedLines"],
  "races without a queue": ["TestF02OneWinnerPerRace", "TestF03OneOfAHundredWins"],
};

export default async function p08() {
  let stack, plain;
  try {
    return await gate("P08 a fair waiting room", join(root, "evidence", "gates", "p08.json"), async (step) => {
      const test = Instance.test();
      [stack, plain] = [await Instance.disposable("p08", {}, { cache: true }), await Instance.disposable("p08b")];
      await step("build, and start two empty stacks, one of them without Redis", async () => {
        await Promise.all([build(), ...[stack, plain].map((s) => s.startPostgres())]);
        await Promise.all([stack, plain].map(async (s) => { await s.migrate(); await s.startAll(); }));
      });
      await step("without Redis: ready, and a crowd is served", async () => {
        const { status, body } = await get(`${plain.origin}/health/ready`);
        expect(status === 200 && body.dependencies.cache.status === "not_configured", JSON.stringify(body));
        const id = (await run(bin("sim"), ["-url", plain.origin, "-preset", "waiting-room"], { capture: true })).stdout.trim();
        const { stdout } = await run(bin("verify"), ["run", id], { env: plain.toolEnv(), capture: true });
        return { readiness: body.status, cache: body.dependencies.cache.status, run: id, verdict: JSON.parse(stdout).verdict };
      });
      let big;
      await step("F18: 3,000 people at a line for 600, and a purchase in the middle of it", async () => { const r = await rush(stack); big = r.big; return r.result; });
      await step("F15: Redis killed, the line goes on, an empty Redis is filled again", () => loseCache(stack, big));
      await step("the API and its dispatcher killed while calling people, then started again", () => loseDispatcher(stack, big));
      await step("sold out: everybody still waiting is told, and a separate check agrees", () => sellOut(stack, big));
      await step("F19: two crowds with the same names, keys and seats at once", () => twoCrowds(stack));
      await step("record the waiting room for the page", async () => {
        const { trace, line } = await recordRoom(stack, join(root, "evidence", "recordings", "waiting-room"));
        return { run: trace.runId, line };
      });
      await step("what the cache is worth: the same questions with Redis and without", async () => {
        const m = { schema: 1, kind: "rush.measurement", source: "measured", measuredAt: new Date().toISOString(), revision: await revision(), machine: machine(), ...(await measure(stack)) };
        const dir = join(root, "evidence", "position-cache");
        mkdirSync(dir, { recursive: true });
        writeFileSync(join(dir, "measurement.json"), JSON.stringify(m, null, 1) + "\n");
        writeFileSync(join(dir, "measurement.txt"), explainMeasurement(m, m));
        return m.results.map((r) => ({ waiting: r.waiting, redis: r.redis, postgres: r.postgres }));
      });
      const [go, page] = [
        integration({ verbose: true, capture: true, packages: ["admission", "booking", "httpapi", "verify", "manifest", "config"].map((p) => `./internal/${p}`) }), recordedPage("line")];
      page.catch(() => {});
      await step("Go tests on real PostgreSQL and Redis with the race detector", async () => {
        const { raceDetector, output } = await go;
        mkdirSync(join(test.dir, "logs"), { recursive: true });
        writeFileSync(join(test.dir, "logs", "p08.log"), output);
        expect(!/--- SKIP/.test(output), "a test was skipped");
        for (const name of Object.values(tests).flat()) expect(output.includes(`--- PASS: ${name} `), `${name} did not run`);
        return { raceDetector, tests };
      });
      await step("browser: the chart matches its recording", () => page);
      await step("thirteen sabotaged versions are each caught", async () => {
        const results = await mutate("p08");
        expect(results.length === 13 && results.every((r) => r.caught), JSON.stringify(results, null, 2));
        return results;
      });
    });
  } finally {
    await Promise.all([stack?.destroy(), plain?.destroy()]);
  }
}
