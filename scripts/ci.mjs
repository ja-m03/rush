// What the workflow on GitHub runs, and what anybody can run here. The same
// commands, so a green check there means the same as one on this computer.
import { join } from "node:path";
import { closeSync, existsSync, fsync, mkdirSync, openSync, readFileSync, statSync, unlinkSync, writeSync } from "node:fs";
import { Instance } from "./instance.mjs";
import { integration, onlyOutOfTime, whatFailed } from "./integration.mjs";
import { bin, build, expect, goEnv, goExe, root, run } from "./lib.mjs";
import { claimsCheck } from "./claims.mjs";
import { documentsCheck, gatesCheck, tell, workflowsCheck } from "./release.mjs";
import { basePath, packSite } from "./site.mjs";
import { buildWeb, livePage, prepareWeb, sitePage } from "./web.mjs";

const web = join(root, "web"), tool = (...path) => join(web, "node_modules", ...path);
const node = (file, ...args) => run(process.execPath, [file, ...args], { cwd: web, capture: true, env: { NO_COLOR: "1" } });
const passed = (stdout) => stdout.match(/Tests .*/)?.[0].replace(/\s+/g, " ");
const must = (rules) => { expect(rules.every((r) => r.ok), `\n${tell(rules)}`); return Object.fromEntries(rules.map((r) => [r.rule, r.found])); };

/** A test that waited too long can mean a fault or a computer that stood still.
 *  This notes how long the disk and the timers paused, and what the database
 *  itself found slow, so that nobody has to guess afterwards. */
function watchForStalls(seconds = 1) {
  const log = join(Instance.test().logs, "postgres.log"), from = existsSync(log) ? statSync(log).size : 0;
  mkdirSync(join(root, ".data"), { recursive: true });
  const file = join(root, ".data", "stall.tmp"), fd = openSync(file, "w"), page = Buffer.alloc(8192), long = [];
  const worst = { disk: 0, timer: 0 }, note = (what, ms) => {
    worst[what] = Math.max(worst[what], Math.round(ms));
    if (ms >= seconds * 1000) long.push(`${new Date().toISOString()} ${what} ${(ms / 1000).toFixed(1)} s`);
  };
  let due = performance.now() + 200, syncing = false, asked = 0;
  const timer = setInterval(() => {
    const now = performance.now();
    note("timer", Math.max(0, now - due)); due = now + 200;
    if (syncing) return;
    syncing = true; asked = now;
    writeSync(fd, page, 0, page.length, 0);
    fsync(fd, () => { syncing = false; note("disk", performance.now() - asked); });
  }, 200);
  return () => {
    clearInterval(timer);
    if (syncing) note("disk", performance.now() - asked);
    try { closeSync(fd); unlinkSync(file); } catch { /* still being synced, and it holds nothing */ }
    const said = (existsSync(log) ? readFileSync(log).subarray(from).toString("utf8") : "").split(/\r?\n/);
    const slow = said.filter((l) => (/duration: \d{4,}|lock timeout/.test(l) && !/DROP DATABASE/.test(l)) || Number(/checkpoint complete.* total=([\d.]+)/.exec(l)?.[1]) >= seconds);
    console.log(`longest pause: disk ${worst.disk} ms, timers ${worst.timer} ms; ${slow.length} slow moments in the database`);
    for (const l of [...long.slice(0, 40), ...slow.slice(0, 80)]) console.log(`      ${l.slice(0, 330)}`);
  };
}

export const parts = {
  /** Go: form, mistakes, unit tests. */
  async go() {
    const [unformatted, , tests] = await Promise.all([
      run(goExe.replace(/go(\.exe)?$/, "gofmt$1"), ["-l", "cmd", "internal", "db", "experiments", "contracts"], { env: goEnv(), capture: true }),
      run(goExe, ["vet", "./..."], { env: goEnv(), capture: true }),
      run(goExe, ["test", "-short", "./..."], { env: goEnv(), capture: true }),
    ]);
    expect(!unformatted.stdout.trim(), `not formatted: ${unformatted.stdout}`);
    return { packages: tests.stdout.match(/^ok/gm).length };
  },
  /** The page: types, unit tests, and that playing a recording ends where it should. */
  async web() {
    await prepareWeb();
    const [, tests] = await Promise.all([node(tool("typescript", "bin", "tsc"), "--noEmit"), node(tool("vitest", "vitest.mjs"), "run")]);
    return passed(tests.stdout);
  },
  /** Everything that needs the database, against a real one. */
  async database() {
    const tell = watchForStalls();
    const all = { capture: true, verbose: true, postgresSettings: { log_lock_waits: "on", log_min_duration_statement: 2000, log_checkpoints: "on" } };
    let output, raceDetector, again = [];
    try { ({ output, raceDetector } = await integration(all).finally(tell)); }
    catch (error) {
      // GitHub's computers stand still for up to eight seconds now and then. A test
      // that ran out of time there has to pass three times on its own, and it is said aloud.
      again = process.env.GITHUB_ACTIONS ? onlyOutOfTime(error.output ?? "") : [];
      if (!again.length) throw error;
      console.log(`::warning title=Out of time at first::${again.join(", ")} failed because time ran out. Now each has to pass three times on its own.\n${whatFailed(error.output)}`);
      for (const name of again) for (let i = 0; i < 3; i++) ({ raceDetector } = await integration({ ...all, only: `^${name}$` }));
      output = error.output;
    }
    const count = (what) => (output.match(new RegExp(`^\\s*--- ${what}: `, "gm")) ?? []).length;
    expect(count("PASS") > 100 && (again.length || !count("FAIL")), `${count("PASS")} passed, ${count("FAIL")} failed`);
    return { passed: count("PASS") + again.length, ...(again.length ? { afterRunningOutOfTime: again } : {}), skipped: count("SKIP"), raceDetector };
  },
  /** One small sale through every program, checked from outside, and the live page in a browser. */
  async smoke() {
    await Promise.all([build(), buildWeb()]);
    const stack = await Instance.disposable("smoke");
    try {
      await stack.startPostgres();
      await stack.migrate();
      await run(bin("baseline"), ["setup"], { env: stack.toolEnv(), capture: true });
      await stack.startAll();
      const { stdout } = await run(bin("sim"), ["-url", stack.origin], { capture: true }), id = /run (run_\w+)/.exec(stdout)[1];
      const verdict = JSON.parse((await run(bin("verify"), ["run", id], { env: stack.toolEnv(), capture: true })).stdout).verdict;
      expect(verdict === "ONE_WINNER", verdict);
      return { run: id, verdict, browser: await livePage(stack.origin, "e2e/live.spec.ts", { RUSH_PROVIDER_URL: stack.providerOrigin }) };
    } finally { await stack.destroy(); }
  },
  /** The page for others, below a path, judged by the guard and walked in a browser. */
  async site({ base = "/rush", dir } = {}) {
    const packed = await packSite({ base, dir });
    return { ...must(packed.rules), browser: await sitePage(packed) };
  },
  /** What the documents and the reports say about this source. */
  async evidence({ coming } = {}) { return must([documentsCheck(coming), claimsCheck(), workflowsCheck(), await gatesCheck(["p18", "p19"])]); },
};

export async function ci(args) {
  const at = args.indexOf("--base"), base = basePath(at < 0 ? undefined : args[at + 1]), names = args.filter((_, i) => at < 0 || (i !== at && i !== at + 1));
  const chosen = names.length ? names : Object.keys(parts);
  for (const n of chosen) if (!Object.hasOwn(parts, n)) throw new Error(`name a part: ${Object.keys(parts).join(", ")}`);
  let ok = true;
  for (const n of chosen) { // one after the other: a small computer has to be enough
    const started = performance.now();
    try { console.log(`pass  ${n}  ${JSON.stringify(await parts[n](n === "site" ? { base } : undefined))}`); }
    catch (error) { ok = false; console.log(`FAIL  ${n}  ${error.message}\n${whatFailed(error.output ?? "") || (error.output ?? "").slice(-6000)}`); }
    console.log(`      ${((performance.now() - started) / 1000).toFixed(1)} s`);
  }
  return ok;
}
