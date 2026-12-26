import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { Instance } from "../instance.mjs";
import { integration } from "../integration.mjs";
import { bin, build, expect, gate, root, run } from "../lib.mjs";
import { mutate } from "../mutate.mjs";
import { recordProtected } from "../record.mjs";

export default function p02() {
  return gate("P02 protected claim", join(root, "evidence", "gates", "p02.json"), async (step) => {
    const dev = Instance.dev(), test = Instance.test();
    await step("build and start both databases", () => Promise.all([build(), dev.startPostgres(), test.startPostgres()]).then(([rev]) => rev));
    await step("migrate and start API, worker and provider", async () => { await dev.migrate(); return dev.startAll(); });
    await step("record a protected duel, verified by a separate process", () =>
      recordProtected(dev, join(root, "evidence", "recordings", "duel-protected")));
    await step("ten 100-buyer races on the running service: 1 paid order, 99 conflicts each", async () => {
      const out = [];
      for (let i = 0; i < 10; i++) {
        const dir = join(dev.dir, "collision");
        mkdirSync(dir, { recursive: true });
        await run(bin("sim"), ["-url", dev.origin, "-preset", "collision", "-out", dir], { capture: true });
        const { stdout } = await run(bin("verify"), ["protected", join(dir, "trace.json")], { env: dev.toolEnv(), capture: true });
        const t = JSON.parse(readFileSync(join(dir, "trace.json"), "utf8"));
        const tally = { run: t.runId, sold: 0, conflicts: 0, other: 0, databaseSessions: new Set(t.replies.map((r) => r.backendPid)).size,
          verdict: JSON.parse(stdout).verdict, payments: JSON.parse(stdout).payments };
        for (const r of t.replies)
          tally[r.status === "confirmed" && r.ref ? "sold" : r.httpStatus === 409 && r.code === "SEAT_UNAVAILABLE" ? "conflicts" : "other"]++;
        expect(tally.sold === 1 && tally.payments.captures === 1 && tally.payments.authorizations === 1 && tally.conflicts === 99 && tally.other === 0 && tally.verdict === "ONE_WINNER", JSON.stringify(tally));
        out.push(tally);
      }
      return out;
    });
    await step("Go tests on real PostgreSQL with the race detector", async () => {
      const { raceDetector, output } = await integration({ verbose: true, capture: true });
      writeFileSync(join(dev.dir, "logs", "integration.log"), output);
      expect(!/--- SKIP/.test(output), "a test was skipped");
      return { raceDetector, passed: (output.match(/--- PASS/g) ?? []).length, notes: [...output.matchAll(/claims_test\.go:\d+: (.*)/g)].map((m) => m[1].trim()) };
    });
    await step("four sabotaged versions are each caught", async () => {
      const results = await mutate("p02");
      expect(results.every((r) => r.caught), JSON.stringify(results, null, 2));
      return results;
    });
    await test.stopPostgres();
  });
}
