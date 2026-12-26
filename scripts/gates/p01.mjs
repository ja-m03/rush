import { join } from "node:path";
import { readFileSync, writeFileSync } from "node:fs";
import { Instance } from "../instance.mjs";
import { bin, build, expect, gate, root, run } from "../lib.mjs";
import { recordBaseline } from "../record.mjs";

const recording = join(root, "evidence", "recordings", "duel-baseline");

export default function p01() {
  return gate("P01 undeniable bug", join(root, "evidence", "gates", "p01.json"), async (step) => {
    const dev = Instance.dev();
    await step("build and start PostgreSQL", () => Promise.all([build(), dev.startPostgres()]).then(([rev]) => rev));
    await step("create the separate experiment database", async () => {
      await dev.migrate();
      await run(bin("baseline"), ["setup"], { env: dev.toolEnv() });
    });
    await step("three separate checkers exit 1 and name both receipts", () => recordBaseline(dev, recording));
    await step("a recording with one reply removed exits 2, not 1", async () => {
      const t = JSON.parse(readFileSync(join(recording, "trace.json"), "utf8"));
      t.replies.pop();
      const damaged = join(dev.dir, "damaged-trace.json");
      writeFileSync(damaged, JSON.stringify(t));
      const { code, stdout } = await run(bin("verify"), ["trace", damaged], { capture: true, allow: [0, 1, 2] });
      expect(code === 2, `exit ${code}`);
      return JSON.parse(stdout).checks.filter((c) => !c.ok && c.id === "I8").map((c) => c.detail);
    });
    await step("300 races without a barrier, counted as they fell", async () => {
      const { stdout } = await run(bin("baseline"), ["trials", "-n", "300"], { env: dev.toolEnv(), capture: true });
      writeFileSync(join(root, "evidence", "baseline-unforced.json"), JSON.stringify(JSON.parse(stdout), null, 2) + "\n");
      return JSON.parse(stdout).verdicts;
    });
  });
}
