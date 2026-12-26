import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { Instance } from "../instance.mjs";
import { integration } from "../integration.mjs";
import { bin, build, buildCrashWorker, expect, gate, goEnv, goExe, machine, revision, root, run } from "../lib.mjs";
import { mutate } from "../mutate.mjs";
import { boundaries, explain, killAt, lostReply, outage, recording, restartApi, shortSettings, sleeper, startFor, withDefaults } from "../recovery.mjs";
import { recordedPage } from "../web.mjs";

const tests = {
  "F12, F13": ["TestAbandonedAttemptsAreFinishedByTheNextWorker"],
  F23: ["TestF23ReturningWorkerChangesNothing", "TestJobLeases"],
  F24: ["TestF24OutageLeavesAnUnresolvedCaptureUntilReconciled", "TestExhaustedPaymentsStayVisibleAndCanBeReconciled", "TestDyingOnTheLastTryIsNoticed"],
  verifier: ["TestVerifierNoticesDamagedSalesAndPayments"],
  settings: ["TestPaymentTrafficStaysLocalAndSigned", "TestBackoffGrowsStaysCappedAndVaries"],
};
const kills = { leased: "F12", answered: "F13", uncommitted: "Half-written sale", committed: "Just saved" };

export default async function p07() {
  let stack, normal;
  try {
    return await gate("P07 recovery at the worst moment", join(root, "evidence", "gates", "p07.json"), async (step) => {
      const test = Instance.test(), found = {};
      // The short lease saves waiting. The second stack runs with the settings people use.
      [stack, normal] = [await Instance.disposable("p07", shortSettings), await Instance.disposable("p07b")];
      await step("build, and start two empty stacks", async () => {
        await Promise.all([build().then(buildCrashWorker), stack.initPostgres(), normal.initPostgres(), test.startPostgres()]);
        await Promise.all([startFor(stack, { callbacks: false }), startFor(normal, { callbacks: true })]);
        return { shortLease: shortSettings, otherStack: "default settings" };
      });
      await step("the normal worker has no pause points, and the test worker only runs on disposable stacks", async () => {
        await run(goExe, ["vet", "-tags", "crashtest", "./cmd/worker"], { env: goEnv() });
        const has = (name) => readFileSync(bin(name)).includes("RUSH_PAUSE");
        expect(!has("worker") && has("worker-crashtest"), "the pause points are in the wrong program");
        const refused = await Instance.dev().start("worker", { binary: "worker-crashtest" }).then(() => false, (e) => e.message);
        expect(refused === "only a disposable instance may run the crash test worker", `${refused}`);
        return refused;
      });
      const defaults = withDefaults(normal); // waits for a real 15 second lease meanwhile
      defaults.catch(() => {}); // reported by its own step
      for (const boundary of Object.keys(boundaries))
        await step(`${kills[boundary]}: worker killed ${boundaries[boundary]}, four payments each`, async () => {
          found[boundary] = await killAt(stack, boundary);
          return found[boundary].map(({ timeline, ...rest }) => rest);
        });
      await step("F23: a frozen worker wakes up after its job was finished", async () => { found.sleeper = await sleeper(stack); return found.sleeper; });
      await step("F24: twelve failed captures, an unresolved payment, one reconciliation", async () => { found.outage = await outage(stack); return found.outage; });
      await step("a lost reply on its own: nothing crashes, the retry finds the same checkout", async () => { found.lostReply = await lostReply(stack); return found.lostReply; });
      await step("F14: API restarted cleanly, then killed together with its database, every row the same", async () => { found.restartApi = await restartApi(stack); return found.restartApi; });
      await step("the same kill with default settings: 15 second lease, callbacks on", () => defaults);
      await step("save the stories for the page", async () => {
        const m = machine();
        const r = recording(found, { recordedAt: new Date().toISOString(), revision: await revision(), environment: { os: m.os, logicalCpus: m.logicalCpus },
          settings: { leaseMs: 3000, defaultLeaseMs: 15000 }, interrupted: Object.values(boundaries).length * found.leased.length });
        mkdirSync(join(root, "evidence", "recovery"), { recursive: true });
        writeFileSync(join(root, "evidence", "recovery", "recovery.json"), JSON.stringify(r, null, 1) + "\n");
        writeFileSync(join(root, "evidence", "recovery", "stories.txt"), ["Measured by `rush gate p07` on throwaway stacks with real processes. Payments are synthetic.",
          "The lease was 3 seconds to save waiting. People run it with 15, see the last step of the gate.", "Process numbers and times come from this one run.", "",
          ...r.cases.map((c) => `${c.scenario}. ${explain(c)}\n`)].join("\n"));
        return r.cases.map((c) => `${c.scenario}: ${c.how}`);
      });
      const [go, page] = [
        integration({ verbose: true, capture: true, packages: ["httpapi", "worker", "config", "provider", "store", "verify", "booking"].map((p) => `./internal/${p}`) }), recordedPage("recovery")];
      page.catch(() => {});
      await step("Go tests on real PostgreSQL with the race detector", async () => {
        const { raceDetector, output } = await go;
        mkdirSync(join(test.dir, "logs"), { recursive: true });
        writeFileSync(join(test.dir, "logs", "p07.log"), output);
        expect(!/--- SKIP/.test(output), "a test was skipped");
        for (const name of Object.values(tests).flat()) expect(output.includes(`--- PASS: ${name} `), `${name} did not run`);
        return { raceDetector, tests };
      });
      await step("browser: every story on the page matches its recording", () => page);
      await step("seven sabotaged versions are each caught", async () => {
        const results = await mutate("p07");
        expect(results.length === 7 && results.every((r) => r.caught), JSON.stringify(results, null, 2));
        return results;
      });
      await test.stopPostgres();
    });
  } finally {
    await Promise.all([stack?.destroy(), normal?.destroy()]);
  }
}
