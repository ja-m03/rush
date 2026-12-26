import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { frames } from "../frames.mjs";
import { Instance } from "../instance.mjs";
import { integration } from "../integration.mjs";
import { build, expect, gate, root, run } from "../lib.mjs";
import { mutate } from "../mutate.mjs";
import { recordShow } from "../record.mjs";
import { shortSettings } from "../recovery.mjs";
import { livePage, recordedPage } from "../web.mjs";

const tests = ["TestSeatHistoryIsTheWholeChain", "TestContractMatchesRoutes", "TestF04IdenticalCommandsShareOneAnswer", "TestF06LostReplyLeadsToTheSameOrder"];

export default async function p11() {
  let stack;
  try {
    return await gate("P11 the venue and the seat inspector", join(root, "evidence", "gates", "p11.json"), async (step) => {
      stack = await Instance.disposable("p11", shortSettings, { cache: true });
      await step("build, and start an empty stack", async () => {
        await Promise.all([build(), stack.startPostgres()]);
        await stack.migrate();
        await stack.startAll();
      });
      await step("show: 1,500 buyers for all 1,000 seats, with the evidence of every seat", async () => {
        const r = await recordShow(stack, join(root, "evidence", "recordings", "audience-show"));
        expect(r.stream.seats.rows === 25 && r.stream.seats.receipts === r.totals.outcomes.booked, `evidence of ${r.stream.seats.rows} rows with ${r.stream.seats.receipts} receipts, ${r.totals.outcomes.booked} booked`);
        return r;
      });
      await step("unit tests: 1,000 seats in their places, evidence against the stream, wording of the sale", async () => {
        const { stdout } = await run(process.execPath, [join(root, "web", "node_modules", "vitest", "vitest.mjs"), "run", "tests/venue.test.ts", "tests/room.test.ts"], { cwd: join(root, "web"), capture: true, env: { NO_COLOR: "1" } });
        return stdout.match(/Tests .*/)[0].replace(/\s+/g, " ");
      });
      await step("browser: pointer, keyboard and list, counts against the events, 1440 to 320 pixels", () => recordedPage("room"));
      await step("browser: the inspector and a page that hardly draws, during a live sale", () => livePage(stack.origin, "crowd.live"));
      await stack.stopAll();
      await step("frames while the show is played", async () => {
        const seen = await frames(), desktop = seen.cases.filter((c) => c.processorSlowdown === 1);
        // On a desktop it has to be smooth. The slowed phone is written down as it is.
        for (const c of desktop) for (const k of ["realSpeed", "zooming"]) expect(c[k].droppedPercent <= 5, `${c.case}, ${k}: ${JSON.stringify(c[k])}`);
        return seen;
      });
      await step("Go tests on real PostgreSQL with the race detector", async () => {
        const { raceDetector, output } = await integration({ verbose: true, capture: true, packages: ["booking", "httpapi", "store"].map((p) => `./internal/${p}`) });
        const logs = join(Instance.test().dir, "logs");
        mkdirSync(logs, { recursive: true });
        writeFileSync(join(logs, "p11.log"), output);
        for (const name of tests) expect(output.includes(`--- PASS: ${name} `), `${name} did not run`);
        return { raceDetector, tests };
      });
      await step("four sabotaged versions are each caught", async () => {
        const results = await mutate("p11");
        expect(results.length === 4 && results.every((r) => r.caught), JSON.stringify(results, null, 2));
        return results;
      });
    });
  } finally { await stack?.destroy(); }
}
