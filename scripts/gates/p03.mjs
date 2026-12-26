import { mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { Instance } from "../instance.mjs";
import { bin, build, expect, gate, goEnv, goExe, root, run } from "../lib.mjs";
import { buildWeb, e2e } from "../web.mjs";

export default function p03() {
  return gate("P03 first vertical slice", join(root, "evidence", "gates", "p03.json"), async (step) => {
    const dev = Instance.dev(), web = join(root, "web");
    await step("build the page and the programs", () => Promise.all([buildWeb(), build(), dev.startPostgres()]).then(([, rev]) => rev));
    await step("fast checks: Go vet and unit tests, reducer, schema and venue tests", () => Promise.all([
      run(goExe, ["vet", "./..."], { env: goEnv(), capture: true }),
      run(goExe, ["test", "-short", "./..."], { env: goEnv(), capture: true }),
      run(process.execPath, [join(web, "node_modules", "vitest", "vitest.mjs"), "run"], { cwd: web, capture: true }),
    ]).then(([, , v]) => /Tests\s+(.*)/.exec(v.stdout.replace(/\x1b\[[0-9;]*m/g, ""))?.[1]));
    await step("start the live stack", async () => { await dev.migrate(); return dev.startAll(); });
    await step("recordings shown on the page came from the current Go source", async () => {
      const rev = await build();
      for (const name of ["duel-baseline", "duel-protected"]) {
        const t = JSON.parse(readFileSync(join(root, "evidence", "recordings", name, "trace.json"), "utf8"));
        expect(t.revision === rev, `${name} was recorded at ${t.revision}, source is ${rev}. Run gate p01 and p02 again`);
      }
      return rev;
    });
    await step("browser: live page against the database, then the replay with the service stopped", async () => {
      const shots = join(root, "docs", "images");
      mkdirSync(shots, { recursive: true });
      const output = await e2e({ capture: true, shots });
      return output.flatMap((o) => o.match(/\d+ passed.*/g) ?? []);
    });
    await step("the last live run still verifies from a separate process", async () => {
      const { stdout: story } = await run(bin("sim"), ["-url", dev.origin], { capture: true });
      const id = /run (run_\w+)/.exec(story)[1];
      const { stdout } = await run(bin("verify"), ["run", id], { env: dev.toolEnv(), capture: true });
      return { run: id, verdict: JSON.parse(stdout).verdict };
    });
  });
}
