import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { controls, drill, drills } from "../client.mjs";
import { Instance } from "../instance.mjs";
import { integration } from "../integration.mjs";
import { bin, build, expect, gate, pgExe, root, run, sleep } from "../lib.mjs";
import { mutate } from "../mutate.mjs";
import { recordDrill } from "../record.mjs";
import { livePage, recordedPage } from "../web.mjs";

const tests = {
  "promises, and records that lie": ["TestDrillsKeepTheirPromises"],
  "stopped at every point": ["TestStoppedDrillsLeaveNothingBehind"],
  buttons: ["TestDrillButtons"],
  "local only": ["TestDrillsOnlyReachThisMachine"],
  "separate crews": ["TestCrewsDoNotShareJobs"],
  harness: ["TestHarnessControlsOneProcessOfItsOwn", "TestForgottenWorkerIsEnded", "TestSpareWorkerHasFixedSettings", ...(process.platform === "win32" ? ["TestWorkerHasNoWindow"] : [])],
};
const alive = (pid) => { try { process.kill(pid, 0); return true; } catch { return false; } };

/** What is still open or running after an experiment. */
async function left(stack, trace) {
  const { stdout } = await run(pgExe("psql"), ["-XAtqc", `SELECT (SELECT count(*) FROM seats WHERE run_id = '${trace.runId}' AND state NOT IN ('AVAILABLE', 'CONFIRMED')),
    (SELECT count(*) FROM jobs WHERE run_id = '${trace.runId}' AND state <> 'DONE'), (SELECT count(*) FROM orders WHERE run_id = '${trace.runId}')`, stack.toolEnv().RUSH_VERIFY_DATABASE_URL], { capture: true });
  const [openSeats, openJobs, orders] = stdout.trim().split("|").map(Number);
  const workers = [...new Set(trace.steps.filter((s) => s.by === "harness").map((s) => s.pid))];
  return { openSeats, openJobs, orders, workers: workers.length, workersStillRunning: workers.filter(alive).length };
}

/** Twenty clicks at once, for each control. One of them counts. */
async function clicks(stack) {
  const ask = await controls(stack.origin), seen = {};
  const runs = async () => Number((await run(pgExe("psql"), ["-XAtqc", "SELECT count(*) FROM runs", stack.toolEnv().RUSH_VERIFY_DATABASE_URL], { capture: true })).stdout);
  for (const { name } of drills) {
    await sleep(1100);
    const before = await runs();
    const answers = await Promise.all(Array.from({ length: 20 }, () => ask("POST", "/local/drills", { name })));
    const count = (status) => answers.filter((a) => a.status === status).length;
    expect(count(202) === 1 && count(409) === 19, `${name}: ${answers.map((a) => a.status)}`);
    let state;
    for (const until = Date.now() + 30_000; ; await sleep(25)) {
      state = (await ask("GET", "/local/drills")).body;
      if (state.state === "done") break;
      expect(state.state !== "failed" && Date.now() < until, `${name}: ${JSON.stringify(state)}`);
    }
    expect((await ask("POST", "/local/drills", { name })).status === 429, `${name}: the next one may start without a pause`);
    const made = (await runs()) - before, { body } = await ask("GET", `/v1/runs/${state.runId}/report`);
    expect(made === 1 && body.trace.promises.every((p) => p.ok) && body.report.verdict === "ONE_WINNER", `${name}: ${made} runs, ${JSON.stringify(body.trace.promises)}`);
    seen[name] = { clicks: 20, started: 1, refused: 19, runs: made };
  }
  return seen;
}

/** Stops each one in the middle. For the worker that is right after it was killed. */
async function cancellations(stack) {
  const seen = {};
  for (const { name } of drills) {
    await sleep(1100);
    const { trace, report } = await drill(stack.origin, name, { stopWhen: (s) => s.state === "running" && (name !== "worker-restart" || /is killed|Nobody is working|Another worker/.test(s.doing)) });
    expect(trace.stopped === "asked" && trace.promises.length === 0, `${name} was not stopped: ${trace.stopped} ${JSON.stringify(trace.promises)}`);
    const rest = await left(stack, trace);
    expect(rest.openSeats + rest.openJobs + rest.workersStillRunning === 0 && rest.orders <= 1, `${name}: ${JSON.stringify(rest)}`);
    expect(report.verdict !== "OVERSOLD", `${name}: ${report.verdict}`);
    seen[name] = { ...rest, tookMs: trace.tookMs };
  }
  expect(seen["worker-restart"].workers === 2, "the killed worker had no successor to finish its payment");
  return seen;
}

/** No address, program or amount can be chosen, and the services refuse to be set up for another computer. */
async function onlyHere(stack) {
  const ask = await controls(stack.origin), refused = {};
  const [{ name }] = drills;
  for (const body of [{ name: "http://example.com" }, { name, url: "http://example.com" }, { name, harness: "http://192.0.2.10" }, { name, command: "calc" }, { name, pid: 4 }, { name, buyers: 1e6 }, { name, limitMs: 1e9 }]) {
    const { status } = await ask("POST", "/local/drills", body);
    expect(status === 400 || status === 422, `${JSON.stringify(body)}: ${status}`);
    refused[JSON.stringify(body)] = status;
  }
  const start = async (program, setting, value, env) => {
    const r = await run(bin(program), [], { capture: true, allow: [0, 1], env: { ...env, [setting]: value } });
    expect(r.code === 1 && (r.stdout + r.stderr).includes(setting), `${program} started with ${setting}=${value}`);
    refused[`${program} with ${setting}=${value}`] = "does not start";
  };
  await start("api", "RUSH_HARNESS_URL", "http://192.0.2.10:8096", { ...stack.apiEnv(), RUSH_API_ADDR: "127.0.0.1:0" });
  await start("api", "RUSH_PAYMENT_CONTROL_URL", "http://192.0.2.10:8092", { ...stack.apiEnv(), RUSH_API_ADDR: "127.0.0.1:0" });
  await start("harness", "RUSH_HARNESS_ADDR", "0.0.0.0:0", stack.harnessEnv());
  await start("harness", "RUSH_HARNESS_SECRET", "", stack.harnessEnv());
  const r = await fetch(`${stack.harnessOrigin}/worker/kill`, { method: "POST" });
  expect(r.status === 401, `the harness obeys anybody: ${r.status}`);
  refused["the harness without its secret"] = r.status;
  return refused;
}

export default async function p12() {
  let stack;
  try {
    return await gate("P12 breaking it on purpose", join(root, "evidence", "gates", "p12.json"), async (step) => {
      stack = await Instance.disposable("p12");
      await step("build, and start an empty stack", async () => {
        await Promise.all([build(), stack.startPostgres()]);
        await stack.migrate();
        await stack.startAll();
      });
      await step("all six controls to the end, each checked by a separate program and recorded", async () => {
        const seen = {};
        for (const { name } of drills) seen[name] = await recordDrill(stack, name, join(root, "evidence", "recordings", "drills", name));
        return seen;
      });
      await step("twenty clicks at once start one", () => clicks(stack));
      await step("stopped halfway: no open seat, no open payment, no worker left", () => cancellations(stack));
      await step("nothing but a name can be chosen, and nothing leads to another computer", () => onlyHere(stack));
      await step("browser: every control from its recording, the lab, the map, 1440 to 320 pixels", () => recordedPage("drills"));
      await step("unit tests: every order of events in the lab, damaged records, words for every state", async () => {
        const { stdout } = await run(process.execPath, [join(root, "web", "node_modules", "vitest", "vitest.mjs"), "run", "tests/lab.test.ts", "tests/drills.test.ts"], { cwd: join(root, "web"), capture: true, env: { NO_COLOR: "1" } });
        return stdout.match(/Tests .*/)[0].replace(/\s+/g, " ");
      });
      await step("browser: every control live, repeated clicks, reload and stop", () => livePage(stack.origin, "drills.live"));
      await stack.stopAll();
      await step("Go tests on real PostgreSQL with the race detector", async () => {
        const { raceDetector, output } = await integration({ verbose: true, capture: true, packages: ["harness", "httpapi", "booking", "config", "local"].map((p) => `./internal/${p}`) });
        const logs = join(Instance.test().dir, "logs");
        mkdirSync(logs, { recursive: true });
        writeFileSync(join(logs, "p12.log"), output);
        for (const name of Object.values(tests).flat()) expect(output.includes(`--- PASS: ${name} `), `${name} did not run`);
        return { raceDetector, tests };
      });
      await step("five sabotaged versions are each caught", async () => {
        const results = await mutate("p12");
        expect(results.length === 5 && results.every((r) => r.caught), JSON.stringify(results, null, 2));
        return results;
      });
    });
  } finally { await stack?.destroy(); }
}
