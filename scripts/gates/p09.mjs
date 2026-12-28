import { createHash } from "node:crypto";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { join } from "node:path";
import { audience } from "../audience.mjs";
import { Instance } from "../instance.mjs";
import { integration } from "../integration.mjs";
import { bin, build, expect, gate, root, run } from "../lib.mjs";
import { mutate } from "../mutate.mjs";
import { recordCrowd, recordStoppedCrowd } from "../record.mjs";
import { livePage, recordedPage } from "../web.mjs";

const tests = {
  "frozen inputs": ["TestSameInputsSameBytes", "TestDiceAreTheKnownGenerator", "TestCrowdsAreWhatTheySay"],
  "local only": ["TestGeneratorCannotLeaveThisMachine"],
  limits: ["TestRequestsShareABoundedNumberOfConnections", "TestWaitingForAConnectionIsNotTheServicesTime", "TestPreflightRefusesSurprises", "TestCrowdHasADeadlineAndALimit"],
  "kill switch and drain": ["TestStoppedCrowdSaysWhatIsMissing"],
  accounting: ["TestCrowdIsReconciledBuyerByBuyer", "TestTotalsCoverEverybody", "TestPercentiles"],
  button: ["TestAudienceButton"],
};
const presets = ["duel", "collision", "smoke", "soak", "show", "rung-2500", "rung-5000", "release"];

/** Writes the files with two separate processes and compares every byte. */
async function generateTwice(dir) {
  const digest = (d, p) => createHash("sha256").update(readFileSync(join(d, `${p}.json`))).digest("hex");
  const dirs = ["first", "second", "other-seed"].map((d) => join(dir, d));
  await Promise.all(dirs.map((d, i) => run(bin("sim"), ["-generate", d, ...(i === 2 ? ["-seed", "43"] : [])], { capture: true })));
  const result = {};
  for (const p of presets) {
    const [a, b, other] = dirs.map((d) => digest(d, p)), frozen = digest(join(root, "contracts", "manifests"), p);
    expect(a === b && a === frozen, `${p}: ${a}, ${b}, committed ${frozen}`);
    expect(a !== other, `${p}: seed 43 gave the same bytes`);
    result[p] = a;
  }
  return result;
}

/** Every way to name another computer ends before a run exists. */
async function onlyThisMachine(stack) {
  let proxied = 0;
  const proxy = createServer((_, res) => { proxied++; res.end(); });
  await new Promise((ok) => proxy.listen(0, "127.0.0.1", ok));
  const at = `http://127.0.0.1:${proxy.address().port}`;
  const refused = {};
  try {
    const good = { url: stack.origin, provider: stack.providerOrigin };
    const elsewhere = ["http://example.com", "http://192.0.2.10:8090", "http://10.0.0.1", "http://0.0.0.0:8090", "https://127.0.0.1:8090", "http://127.0.0.1.example.com", "http://user@127.0.0.1:8090", "http://127.0.0.1:8090/path", "file:///etc/hosts"];
    for (const [flag, target] of [...elsewhere.map((t) => ["url", t]), ...elsewhere.map((t) => ["provider", t])]) {
      const both = { ...good, [flag]: target };
      const r = await run(bin("sim"), ["-preset", "smoke", "-url", both.url, "-provider", both.provider], { capture: true, allow: [0, 1, 3] });
      expect(r.code === 1 && !r.stdout.includes("run_"), `-${flag} ${target} was accepted: ${r.stdout}${r.stderr}`);
      refused[`-${flag} ${target}`] = r.stderr.trim();
    }
    // The service has the same rule for the only address it can send test instructions to.
    const api = await run(bin("api"), [], { capture: true, allow: [0, 1], env: { ...stack.apiEnv(), RUSH_API_ADDR: "127.0.0.1:0", RUSH_PAYMENT_CONTROL_URL: "http://192.0.2.10:8092" } });
    expect(api.code === 1 && /RUSH_PAYMENT_CONTROL_URL/.test(api.stdout + api.stderr), `the API started with a remote provider: ${api.stdout}${api.stderr}`);
    refused.RUSH_PAYMENT_CONTROL_URL = "the API does not start";
    const dir = join(stack.dir, "audience", "proxied");
    await run(bin("sim"), ["-preset", "soak", "-url", stack.origin, "-provider", stack.providerOrigin, "-out", dir], { capture: true, env: { HTTP_PROXY: at, http_proxy: at, ALL_PROXY: at, NO_PROXY: "", no_proxy: "" } });
    expect(proxied === 0, `${proxied} requests went to the proxy of the environment`);
    return { refused, requestsThroughAProxy: proxied };
  } finally { proxy.close(); }
}

export default async function p09() {
  let stack;
  try {
    return await gate("P09 the audience simulator", join(root, "evidence", "gates", "p09.json"), async (step) => {
      stack = await Instance.disposable("p09", {}, { cache: true });
      await step("build, and start an empty stack", async () => {
        await Promise.all([build(), stack.startPostgres()]);
        await stack.migrate();
        await stack.startAll();
      });
      await step("the same inputs give the same bytes, for all eight presets", () => generateTwice(join(stack.dir, "generated")));
      await step("a crowd that is stopped says what is missing, and leaves nothing open", () => recordStoppedCrowd(stack, join(root, "evidence", "recordings", "audience-stopped")));
      await step("smoke: 200 buyers for 80 seats, every one of them reconciled", () => recordCrowd(stack, join(root, "evidence", "recordings", "audience-smoke")));
      // These are separate sales, so they can go on at the same time.
      const soak = audience(stack, "soak", { flags: ["-rounds", "3", "-budget", "1m"] });
      const budget = audience(stack, "soak", { dir: join(stack.dir, "audience", "budget"), flags: ["-rounds", "9", "-budget", "1ms"] });
      const local = onlyThisMachine(stack);
      for (const p of [soak, budget, local]) p.catch(() => {}); // reported by their steps
      await step("soak: small mixed runs in a row, every buyer reconciled", async () => {
        const r = await soak;
        expect(r.code === 0 && r.runs.length === 3 && r.runs.every((x) => x.verified === 0 && x.report.verdict === "ONE_WINNER"), JSON.stringify(r.runs.map((x) => x.report), null, 2));
        return r.runs.map(({ journal: j }) => ({ run: j.runId, outcomes: j.totals.outcomes, peakInFlight: j.traffic.peakInFlight }));
      });
      await step("a budget ends a series between two rounds", async () => {
        const r = await budget;
        expect(r.code === 0 && r.runs.length === 1 && /used up after 1 of 9 rounds/.test(r.text), r.text);
        return r.text.trim().split("\n").at(-1);
      });
      await step("a large crowd is refused unless asked for", async () => {
        const said = {};
        for (const preset of ["show", "release"]) {
          const r = await run(bin("sim"), ["-preset", preset, "-url", stack.origin, "-provider", stack.providerOrigin], { capture: true, allow: [0, 1] });
          expect(r.code === 1 && /-heavy/.test(r.stderr), r.stdout + r.stderr);
          said[preset] = r.stderr.trim();
        }
        return said;
      });
      await step("no way to send it to another computer", () => local);
      await step("browser: both recordings, then the button, the stop and the next crowd live", async () => [await recordedPage("crowd"), await livePage(stack.origin, "crowd.live")].flat());
      await step("Go tests on real PostgreSQL with the race detector", async () => {
        const { raceDetector, output } = await integration({ verbose: true, capture: true, packages: ["audience", "manifest", "trace", "httpapi", "verify", "config", "race"].map((p) => `./internal/${p}`) });
        const logs = join(Instance.test().dir, "logs");
        mkdirSync(logs, { recursive: true });
        writeFileSync(join(logs, "p09.log"), output);
        for (const name of Object.values(tests).flat()) expect(output.includes(`--- PASS: ${name} `), `${name} did not run`);
        return { raceDetector, tests };
      });
      await step("thirteen sabotaged versions are each caught", async () => {
        const results = await mutate("p09");
        expect(results.length === 13 && results.every((r) => r.caught), JSON.stringify(results, null, 2));
        return results;
      });
    });
  } finally { await stack?.destroy(); }
}
