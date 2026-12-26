import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { buyers } from "../client.mjs";
import { Instance } from "../instance.mjs";
import { integration } from "../integration.mjs";
import { bin, build, expect, gate, get, pgExe, root, run, sleep } from "../lib.mjs";
import { mutate } from "../mutate.mjs";

const scenarios = {
  F04: ["TestF04IdenticalCommandsShareOneAnswer", "TestCancellationIsIdempotent"],
  F05: ["TestF05KeyReuseWithAnotherSeatIsRefused", "TestCancellationIsIdempotent"],
  F07: ["TestF07BlockedRequestsJudgeTheDeadlineWhenTheyGetTheRow"],
  F08: ["TestF08SweepersAndNewBuyerRaceForAnExpiredHold"],
  F21: ["TestF21OneBuyerCannotHoldTwoSeats", "TestF21ExpiredHoldFreesItsBuyerForExactlyOneSeat"],
  "exact deadline": ["TestExpiryWinsAtTheExactDeadline", "TestDeadlineIsExactOnEveryPath"],
  "another buyer cancels": ["TestOnlyTheOwnerCancels"],
  "old key after expiry": ["TestOldKeyAfterExpiryReplaysAndTakesNothing"],
  "lock order": ["TestSwappingExpiredSeatsDoesNotDeadlock"],
  "database rules": ["TestDatabaseRefusesWhatTheApplicationShouldNeverTry", "TestVerifierRejectsDamagedTables"],
};

export default function p04() {
  return gate("P04 expiry, retry and ownership", join(root, "evidence", "gates", "p04.json"), async (step) => {
    const dev = Instance.dev(), test = Instance.test();
    let revision;
    await step("build and start both databases", async () => {
      [revision] = await Promise.all([build(), dev.startPostgres(), test.startPostgres()]);
      return revision;
    });
    await step("migrate and start the API with its sweeper", async () => {
      await dev.migrate();
      await dev.startApi();
      return (await get(`${dev.origin}/health/ready`)).body.dependencies.postgres;
    });
    await step("the running sweeper leaves no overdue hold behind", async () => {
      const count = async (where) => Number((await run(pgExe("psql"), ["-d", dev.toolEnv().RUSH_VERIFY_DATABASE_URL, "-XAtc",
        `SELECT count(*) FROM reservations WHERE ${where}`], { capture: true })).stdout.trim());
      const overdue = "state = 'HELD' AND expires_at < clock_timestamp() - interval '5 seconds'";
      let left = await count(overdue);
      for (let i = 0; i < 40 && left > 0; i++) { await sleep(250); left = await count(overdue); }
      expect(left === 0, `${left} holds are still overdue`);
      return { overdue: left, expiredSoFar: await count("state = 'EXPIRED'") };
    });
    await step("on the running service: only the owner cancels, and old keys take nothing", async () => {
      const b = await buyers(dev.origin);
      const said = async (label, reply, status, code) => {
        const r = await reply;
        expect(r.status === status && r.body.code === code, `${label}: ${r.status} ${JSON.stringify(r.body)}`);
        story.push(`${label}: ${status}${code ? " " + code : ""}${r.replayed ? ", stored answer" : ""}`);
        return r;
      };
      const story = [];
      const first = await said("A claims", b.hold(0, "gate-a-hold"), 201);
      await said("B cancels A's hold", b.cancel(1, "gate-b-theft", first.body.holdId), 403, "NOT_HOLD_OWNER");
      await said("A cancels", b.cancel(0, "gate-a-cancel", first.body.holdId), 200);
      const second = await said("B claims", b.hold(1, "gate-b-hold"), 201);
      const again = await said("A repeats the first claim", b.hold(0, "gate-a-hold"), 201);
      expect(again.replayed && again.body.holdId === first.body.holdId, "the old answer changed");
      const seat = (await get(`${dev.origin}/v1/runs/${b.run}/seats/C-07`)).body;
      expect(seat.holdId === second.body.holdId && seat.version === 3, `B lost the seat: ${JSON.stringify(seat)}`);
      const { stdout } = await run(bin("verify"), ["run", b.run], { env: dev.toolEnv(), capture: true });
      return { run: b.run, story, verdict: JSON.parse(stdout).verdict };
    });
    const timeline = join(dev.dir, "timeline.json");
    await step("scenarios on real PostgreSQL with the race detector", async () => {
      const { raceDetector, output } = await integration({ verbose: true, capture: true, env: { RUSH_TIMELINE_OUT: timeline },
        packages: ["./internal/booking", "./internal/httpapi", "./internal/store"] });
      writeFileSync(join(dev.dir, "logs", "p04.log"), output);
      expect(!/--- SKIP/.test(output), "a test was skipped");
      for (const [id, tests] of Object.entries(scenarios))
        for (const name of tests) expect(output.includes(`--- PASS: ${name} `), `${id}: ${name} did not run`);
      return { raceDetector, scenarios, notes: [...output.matchAll(/lifecycle_test\.go:\d+: (.*)/g)].map((m) => m[1].trim()) };
    });
    await step("record the measured expiry race", () => {
      const t = { ...JSON.parse(readFileSync(timeline, "utf8")), revision };
      const dir = join(root, "evidence", "expiry-race");
      mkdirSync(dir, { recursive: true });
      writeFileSync(join(dir, "timeline.json"), JSON.stringify(t, null, 2) + "\n");
      writeFileSync(join(dir, "timeline.txt"), `Expiry race (F07), measured in ${t.runId} at ${revision}.\n` +
        "Milliseconds from the deadline, by the PostgreSQL clock. The hold lasts 3 seconds.\n\n" +
        t.moments.map((m) => `${m.atMs.toFixed(3).padStart(10)}  ${m.what}\n`).join(""));
      return { run: t.runId, moments: t.moments.length };
    });
    await step("six sabotaged versions are each caught", async () => {
      const results = await mutate("p04");
      expect(results.length === 6 && results.every((r) => r.caught), JSON.stringify(results, null, 2));
      return results;
    });
    await test.stopPostgres();
  });
}
