import { mkdirSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { corrupt } from "../corrupt.mjs";
import { audience } from "../audience.mjs";
import { drill, drills } from "../client.mjs";
import { Instance } from "../instance.mjs";
import { integration } from "../integration.mjs";
import { bin, build, expect, gate, revision, root, run } from "../lib.mjs";
import { mutate } from "../mutate.mjs";
import { outage } from "../recovery.mjs";
import { matrix, matrixDir, play, scenarios } from "../scenarios.mjs";

const evidence = join(root, "evidence", "verification"), fixtures = join(root, "internal", "model", "testdata", "sequences");
const write = (name, body) => { mkdirSync(evidence, { recursive: true }); writeFileSync(join(evidence, name), JSON.stringify({ schema: 1, source: "measured", ...body }, null, 1) + "\n"); };
const until = async (what, ask) => { for (let i = 0; ; i++) { const got = await ask(); if (got) return got; expect(i < 200, `never happened: ${what}`); await new Promise((r) => setTimeout(r, 100)); } };

export default async function p15() {
  let stack;
  try {
    return await gate("P15 independent verification", join(root, "evidence", "gates", "p15.json"), async (step) => {
      const before = await revision(), seed = Math.floor(Math.random() * 2 ** 32), test = Instance.test();
      await step("build, and start the test database", () => Promise.all([build(), test.startPostgres()]).then(([rev]) => rev));

      const sequences = async (first, count) => {
        const { output } = await integration({ race: false, verbose: true, capture: true, packages: ["./internal/booking"], only: "^(TestSequencesAgreeWithTheModel|TestStoredSequencesAreRight)$", env: { RUSH_SEED: String(first), RUSH_SEQUENCES: String(count) } });
        const m = /(\d+) sequences from seed (\d+), (\d+) steps, reached: map\[(.*)\]/.exec(output);
        expect(m && /--- PASS: TestStoredSequencesAreRight /.test(output) && !/--- SKIP/.test(output), output.slice(-1500));
        return { firstSeed: Number(m[2]), sequences: Number(m[1]), steps: Number(m[3]), reached: Object.fromEntries([...m[4].matchAll(/(.+?):(\d+)(?: |$)/g)].map(([, k, n]) => [k, Number(n)])) };
      };
      await step("the model finds four broken services, makes each case small, and arrives at the stored files", async () => {
        const { output } = await integration({ race: false, verbose: true, capture: true, packages: ["./internal/model"] });
        const found = [...output.matchAll(/seed (\d+), (\d+) steps down to (\d+) in (\d+) tries: (.*)/g)].map(([, s, from, to, tries, why]) => ({ seed: Number(s), steps: Number(from), smallest: Number(to), tries: Number(tries), difference: why.trim() }));
        expect(found.length === 4 && readdirSync(fixtures).length >= 4, output.slice(-1500));
        return found;
      });
      const damaged = corrupt(); // on a stack of its own, meanwhile
      damaged.catch(() => {}); // reported by its own step
      await step("sequences of holds, checkouts, deadlines, workers and late answers end as the model says", async () => {
        const fixed = await sequences(1, 600), fresh = await sequences(seed, 1500);
        write("sequences.json", { revision: before, what: "Random sequences sent to the booking service on PostgreSQL with the real payment provider, compared with a separate model after every step, then checked by the verifier. Only the clock is a test's.", fixed, fresh });
        return { fixed: `${fixed.sequences} from seed 1, ${fixed.steps} steps`, fresh: `${fresh.sequences} from seed ${seed}, ${fresh.steps} steps`, differences: 0 };
      });
      await step("every kind of evidence is damaged on a copy, and each damage is noticed for the right reason", async () => {
        const { control, results } = await damaged;
        write("corruption.json", { source: "damaged copies, made on purpose. Nothing in here is a result of RUSH", revision: before, control, results });
        expect(results.length === 23 && results.every((r) => r.noticed), `${results.length} of 23, not noticed: ${JSON.stringify(results.filter((r) => !r.noticed), null, 2)}`);
        return { control, noticed: results.map((r) => `${r.category}: ${r.damage}`) };
      });
      await step("F01 to F24, each with its command and what was seen", async () => {
        const results = await play(Object.keys(scenarios)), m = matrix(results);
        writeFileSync(join(matrixDir, "matrix.json"), JSON.stringify(m, null, 1) + "\n");
        expect(!m.failed.length && !m.missing.length && results.length === 24, JSON.stringify([m.failed, m.missing], null, 2));
        // The unprotected copy fails because of its two owners and nothing else.
        const flaw = results[0].processes;
        expect(flaw.verdict === "OVERSOLD" && flaw.receipts.length === 2 && Object.values(flaw.checkers).every((c) => c === 1), JSON.stringify(flaw));
        return { scenarios: m.scenarios.map((s) => `${s.command}: ${s.artifact}`), unprotected: flaw.failing, leftUnfinishedByTheirTest: m.runsLeftUnfinishedByTheirTest.map((x) => `${x.scenario} ${x.runId}: ${x.notHolding.join("; ")}`) };
      });

      await step("every clean sale of a fresh stack passes the complete check, and one that is not clean is named", async () => {
        stack = await Instance.disposable("p15", { RUSH_WORKER_RETRY_CAP_MS: "250" });
        await stack.startPostgres();
        await stack.migrate();
        await stack.startAll();
        const verify = async (...args) => { const { code, stdout } = await run(bin("verify"), args, { env: stack.toolEnv(), capture: true, allow: [0, 1, 2] }); return { code, report: JSON.parse(stdout) }; };
        const crowd = await audience(stack, "smoke"), journals = join(stack.dir, "audience");
        const played = [];
        for (const d of drills) played.push({ name: d.name, run: (await drill(stack.origin, d.name)).trace.runId });
        const all = () => verify("every", "-journals", journals, "200");
        const clean = await until("a clean stack", async () => { const r = await all(); return r.code === 0 && r; });
        // A payment nobody can collect. One among many good ones must not vanish.
        let open;
        await stack.stop("worker");
        const down = await outage(stack, { whileOpen: async () => { open = await all(); } });
        const named = open.report.notClean;
        expect(open.code === 2 && named.length === 1 && named[0].runId === down.run && named[0].unresolved.length === 1 && named[0].unresolved[0].attempts === 12 && named[0].unresolved[0].operation.endsWith(":capture"), JSON.stringify(open.report));
        await stack.start("worker");
        const closed = await until("the reconciled payment", async () => { const r = await all(); return r.code === 0 && r; });
        write("unresolved.json", { revision: before, clean: clean.report, whileOpen: open.report, afterReconciling: closed.report });
        return { crowd: crowd.journal.runId, experiments: played, clean: clean.report.clean, whileOpen: { exitCode: open.code, clean: open.report.clean, notClean: named }, afterReconciling: { exitCode: closed.code, clean: closed.report.clean } };
      });

      await step("Go tests on real PostgreSQL with the race detector", async () => {
        const { raceDetector, output } = await integration({ verbose: true, capture: true, packages: ["httpapi", "booking", "verify", "model", "provider", "worker"].map((p) => `./internal/${p}`) });
        const names = ["TestCompleteCheckNoticesEveryKindOfDamage", "TestStoredSequencesAreRight", "TestSequencesAgreeWithTheModel", "TestBrokenServiceIsFoundAndMadeSmall", "TestModelAgreesWithItself", "TestVerifierImportsNeitherBookingPath"];
        mkdirSync(join(test.dir, "logs"), { recursive: true });
        writeFileSync(join(test.dir, "logs", "p15.log"), output);
        expect(!/--- SKIP/.test(output), "a test was skipped");
        for (const n of names) expect(output.includes(`--- PASS: ${n} `), `${n} did not run`);
        return { raceDetector, names };
      });
      await step("ten sabotaged versions are each caught, and the real source is the same as before", async () => {
        const results = await mutate("p15");
        expect(results.length === 10 && results.every((r) => r.caught), JSON.stringify(results, null, 2));
        const after = await revision();
        expect(after === before, `the source changed from ${before} to ${after}`);
        return { source: after, results };
      });
      await test.stopPostgres();
    });
  } finally { await stack?.destroy(); }
}
