import { join } from "node:path";
import { Instance } from "../instance.mjs";
import { build, expect, gate, get, pgExe, root, run } from "../lib.mjs";

const sentinel = "run_sentinelsentine2";

export default async function p00() {
  let stack;
  try {
    return await gate("P00 reproducible foundation", join(root, "evidence", "gates", "p00.json"), async (step, facts) => {
      facts.runtime = "native PostgreSQL 18.1, no container";
      stack = await Instance.disposable("p00");
      const sql = async (text) => (await run(pgExe("psql"), ["-XAtq", "-v", "ON_ERROR_STOP=1", "-c", text,
        stack.toolEnv().RUSH_OWNER_DATABASE_URL], { capture: true })).stdout.trim();

      await step("build binaries and create an empty cluster", () => Promise.all([build(), stack.initPostgres()]));
      await step("start PostgreSQL", () => stack.startPostgres());
      await step("apply migrations", async () => {
        const { applied } = await stack.migrate();
        expect(applied.length > 0, "a fresh database applied nothing");
        return applied;
      });
      await step("apply migrations again without change", async () => {
        const before = await sql("SELECT string_agg(version || sha256 || applied_at, ',' ORDER BY version) FROM schema_migrations");
        const { applied } = await stack.migrate();
        expect(applied.length === 0, `second pass applied ${applied}`);
        const after = await sql("SELECT string_agg(version || sha256 || applied_at, ',' ORDER BY version) FROM schema_migrations");
        expect(before === after, "migration ledger changed");
      });
      await step("write a sentinel row", () => sql(`INSERT INTO runs (run_id, profile, venue, seed, manifest_sha256, revision, hold_ttl_ms)
        VALUES ('${sentinel}', 'duel', 'sentinel', 1, repeat('0', 64), 'sentinel', 1000)`));
      await step("API becomes ready", () => stack.startApi());
      await step("liveness and readiness answer 200", async () => {
        const live = await get(`${stack.origin}/health/live`), ready = await get(`${stack.origin}/health/ready`);
        expect(live.status === 200 && live.body.instance === stack.name, `live: ${live.status}`);
        expect(ready.status === 200 && ready.body.dependencies.postgres.status === "ok", `ready: ${ready.status}`);
        return ready.body.dependencies;
      });
      await step("stop PostgreSQL while the API runs", () => stack.stopPostgres());
      await step("readiness answers 503, liveness stays 200", async () => {
        const live = await get(`${stack.origin}/health/live`), ready = await get(`${stack.origin}/health/ready`);
        expect(live.status === 200, `live: ${live.status}`);
        expect(ready.status === 503 && ready.body.dependencies.postgres.status === "unavailable", `ready: ${ready.status}`);
        return ready.body.dependencies.postgres;
      });
      await step("restart PostgreSQL, readiness recovers without an API restart", async () => {
        await stack.startPostgres();
        const ready = await get(`${stack.origin}/health/ready`);
        expect(ready.status === 200, `ready: ${ready.status}`);
      });
      await step("sentinel survived the restart", async () => {
        const n = await sql(`SELECT count(*) FROM runs WHERE run_id = '${sentinel}'`);
        expect(n === "1", `found ${n} sentinel rows`);
      });
      await step("stop the stack, storage is kept", async () => {
        await stack.stopApi();
        await stack.stopPostgres();
        expect(!(await stack.apiLive()), "API still answers");
        await stack.startPostgres();
        const n = await sql(`SELECT count(*) FROM runs WHERE run_id = '${sentinel}'`);
        expect(n === "1", "stopping the stack lost data");
      });
    });
  } finally {
    await stack?.destroy();
  }
}
