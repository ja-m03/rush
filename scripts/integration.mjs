import { delimiter, join } from "node:path";
import { existsSync } from "node:fs";
import { availableParallelism } from "node:os";
import { Instance } from "./instance.mjs";
import { exe, gccDir, goEnv, goExe, run } from "./lib.mjs";

// Each of these tests has a database and a crowd of its own. More of them than
// there are real cores only makes them wait for each other, until connections
// time out and a test fails that has found nothing.
const atOnce = Math.max(2, Math.floor(availableParallelism() / 2));
// A package gets three minutes with eight at once, and more time where fewer fit.
const seconds = Math.round(180 * Math.max(1, 8 / atOnce));

/** Of a long output only what failed and why: messages of failed tests, and what was running when time ran out. */
export function whatFailed(output) {
  const lines = output.split(/\r?\n/), failed = new Set(lines.flatMap((l) => /^\s*--- FAIL: (\S+)/.exec(l)?.[1] ?? [])), out = [];
  let of = "", stopped = 0;
  for (const l of lines) {
    of = /^=== (?:RUN|CONT|NAME|PAUSE)\s+(\S+)/.exec(l)?.[1] ?? /^\s*--- \w+: (\S+)/.exec(l)?.[1] ?? of;
    if (/^panic: |^WARNING: DATA RACE/.test(l)) stopped = 40;
    if (stopped-- > 0 || /^FAIL\t|--- FAIL/.test(l) || (failed.has(of) && /^\s+\S+\.go:\d+: /.test(l))) out.push(l.slice(0, 1200));
  }
  return out.slice(0, 200).join("\n");
}

/** The failed tests, if each of them says that it ran out of time and none says
 *  anything worse. Otherwise nothing: a data race, a crash, a wrong verdict or a
 *  failure without a reason is never put down to a slow computer. */
export function onlyOutOfTime(output) {
  if (/^WARNING: DATA RACE|^panic: |^fatal error: /m.test(output)) return [];
  const said = new Map(), failed = new Set();
  let of = "";
  for (const l of output.split(/\r?\n/)) {
    const ended = /^\s*--- (\w+): ([^\s/]+)/.exec(l);
    of = /^=== (?:RUN|CONT|NAME|PAUSE)\s+([^\s/]+)/.exec(l)?.[1] ?? ended?.[2] ?? of;
    if (ended?.[1] === "FAIL") failed.add(of);
    if (/^\s+\S+\.go:\d+: /.test(l)) said.set(of, `${said.get(of) ?? ""}${l}\n`);
  }
  const slow = [...failed].filter((t) => /\b503\b|deadline exceeded|i\/o timeout/.test(said.get(t) ?? "") && !/verdict|OVERSOLD|\bsold\b/i.test(said.get(t)));
  return slow.length === failed.size && slow.length <= 3 ? slow : [];
}

/** Real PostgreSQL on a separate, reusable test cluster. Tests create and drop their own databases. */
export async function integration({ race = true, verbose = false, capture = false, packages = ["./..."], only, env = {}, postgresSettings = {} } = {}) {
  const cluster = Object.assign(Instance.test(), { postgresSettings });
  const [pg, cache] = await Promise.all([cluster.startPostgres(), cluster.startCache()]);
  const compiler = existsSync(join(gccDir, exe("gcc"))) || process.platform !== "win32";
  const detector = race && compiler;
  try {
    const result = await run(goExe, ["test", "-count=1", `-timeout=${seconds}s`, `-parallel=${atOnce}`, ...(verbose ? ["-v"] : []), ...(detector ? ["-race"] : []), ...(only ? ["-run", only] : []), ...packages], {
      capture,
      env: { ...goEnv(), ...env, RUSH_REQUIRE_DB: "1", ...(cluster.cache ? { RUSH_TEST_REDIS_URL: cluster.redisUrl } : {}), RUSH_TEST_SWEEP: "1", RUSH_TEST_ADMIN_URL: cluster.toolEnv().RUSH_ADMIN_DATABASE_URL,
        ...(detector ? { CGO_ENABLED: "1", PATH: `${gccDir}${delimiter}${process.env.PATH}` } : {}) } });
    if (!capture && !cluster.cache) console.log("Redis: not here, tests of the position cache were skipped");
    if (!capture) console.log(`race detector: ${detector ? "on" : "OFF, no C compiler found"}`);
    return { raceDetector: detector, output: result.stdout };
  } finally {
    if (pg !== "already running") await cluster.stopPostgres();
    if (cache === "started") await cluster.stopCache();
  }
}
