import { cpSync, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { before, bench, brief, buildBefore, crowd, endpoint, preflight, published } from "../bench.mjs";
import { comparison, promise, readRuns, render, report, verdicts } from "../benchreport.mjs";
import { Instance } from "../instance.mjs";
import { integration } from "../integration.mjs";
import { build, expect, gate, revision, root, run } from "../lib.mjs";
import { k6Exe, k6Version } from "../load.mjs";
import { mutate } from "../mutate.mjs";

const heavy = process.argv.includes("--heavy") || process.env.CONFIRM_HEAVY === "1";
const tests = { "the change": ["TestNewcomerKnowsHowManyAreAhead", "TestJoiningTwiceKeepsThePlace", "TestLineIsServedInTicketOrder", "TestF18FullLineRefusesTheRest", "TestF15PositionsSurviveLosingTheCache"],
  "the faster check": ["TestFastLineCheckEqualsThePlainOne", "TestVerifierNoticesDamagedLines"], "the crowds": ["TestCrowdsAreWhatTheySay", "TestSameInputsSameBytes", "TestPresetsAreFrozen"] };
const fails = async (what, work, why) => { let said; try { await work(); } catch (e) { said = `${e.message} ${e.output ?? ""}`; } expect(said && why.test(said), `${what}: ${said ?? "was accepted"}`); return said.split("\n")[0].slice(0, 200).trim(); };

/** Nothing but joining differs between the two builds. */
function onlyJoining() {
  const cut = (file) => { const s = readFileSync(join(root, file), "utf8").replaceAll("\r\n", "\n"), a = s.indexOf("func (s *Service) Join("), b = s.indexOf("\n}\n", a); expect(a > 0 && b > a, `${file} has no Join`); return [s.slice(0, a) + s.slice(b), s.slice(a, b)]; };
  const [rest, now] = cut(before.file), [oldRest, was] = cut(before.was);
  expect(rest === oldRest, "the two versions differ outside of Join, so the comparison would not be about one change");
  expect(now !== was, "the two versions are the same");
  return "only Join differs";
}

/** k6 itself refuses to send anything elsewhere, whoever starts it. */
async function k6StaysHere(dir) {
  mkdirSync(dir, { recursive: true });
  for (const [f, v] of [["plan", { run: "run_x", vus: 1, steps: [{ name: "at_1", profile: "look", rate: 1, seconds: 1, startS: 0, offset: 0 }], thresholds: {}, answers: ["ok", "no_answer", "unexpected"] }], ["buyers", [["b", "t"]]], ["seats", ["C-07"]]]) writeFileSync(join(dir, `${f}.json`), JSON.stringify(v));
  const refused = [];
  for (const TARGET of ["http://example.com", "http://192.0.2.10:8090", "http://127.0.0.1.example.com:80", "https://127.0.0.1:8090", "http://127.0.0.1:8090@example.com", "http://localhost:8090", ""]) {
    const r = await run(k6Exe, ["run", "--quiet", "--no-usage-report", "--address", "", join(root, "load", "rush.js")], { capture: true, allow: Array.from({ length: 256 }, (_, i) => i), env: { TARGET, PLAN: join(dir, "plan.json"), BUYERS: join(dir, "buyers.json"), SEATS: join(dir, "seats.json"), OUT: join(dir, "out.json") } });
    expect(r.code !== 0 && /only a service on this computer/.test(r.stderr + r.stdout) && !existsSync(join(dir, "out.json")), `${TARGET || "no target"} was accepted: ${(r.stderr + r.stdout).slice(0, 300)}`);
    refused.push(TARGET || "no target");
  }
  return refused;
}

/** The report must not believe what nobody measured, and must say so when a prediction was wrong. */
async function reportIsStrict(dir) {
  const real = readRuns(), prediction = JSON.parse(readFileSync(promise, "utf8")), one = real.find((r) => r.scenario.variant === "before" && r.files?.["k6-summary.json"]);
  const copy = (id, change) => { const at = join(dir, id, one.id); cpSync(join(published, one.id), at, { recursive: true }); change(at); return join(dir, id); };
  const rewrite = (at, f) => { const p = join(at, "run.json"), r = JSON.parse(readFileSync(p, "utf8")); f(r); writeFileSync(p, JSON.stringify(r)); };
  const said = {
    invented: await fails("invented numbers", () => readRuns(copy("invented", (at) => rewrite(at, (r) => { r.source = "invented"; }))), /says it is invented/),
    edited: await fails("an edited summary", () => readRuns(copy("edited", (at) => writeFileSync(join(at, "k6-summary.json"), "{}\n"))), /is not what was measured/),
    missing: await fails("a missing summary", () => readRuns(copy("missing", (at) => rmSync(join(at, "k6-summary.json")))), /is not what was measured/),
    renamed: await fails("a folder with another name", () => readRuns(copy("renamed", (at) => rewrite(at, (r) => { r.id = "x"; }))), /is not a run folder/),
  };
  // The same runs with before and after exchanged have to turn "faster" into "wrong".
  const swapped = real.map((r) => ({ ...r, scenario: { ...r.scenario, variant: { before: "after", after: "before" }[r.scenario.variant] ?? r.scenario.variant } }));
  expect(verdicts(comparison(swapped).lines, prediction).find((p) => p.id === "ceiling").right === false, "a slower ceiling was called right");
  expect(/\*\*wrong\*\*/.test(render(swapped, prediction).text), "a wrong prediction is not visible in the page");
  const failed = render([...real, { ...one, id: "x", failed: "it broke", clean: false }], prediction).text;
  expect(/`x`.*failed: it broke/.test(failed), "a failed run is not listed");
  return said;
}

/** What is published: complete sets, in turns, of one source each, with nothing private in them. */
async function publishedRuns() {
  const runs = readRuns(), r = report({ check: true }), now = await revision();
  const sets = Object.groupBy(runs, (x) => x.set), latest = (name) => sets[Object.keys(sets).filter((s) => s.endsWith(` ${name}`)).sort().at(-1)] ?? [];
  const [compare, ladder, single] = ["compare", "ladder", "endpoints"].map(latest);
  for (const [name, set] of Object.entries({ compare, ladder, endpoints: single })) {
    expect(set.length && new Set(set.map((x) => x.revision)).size === 1 && new Set(set.map((x) => x.machine.cpu)).size === 1, `${name}: one source and one computer expected`);
    for (const [key, group] of Object.entries(Object.groupBy(set, (x) => `${x.scenario.name} ${x.scenario.variant}`))) expect(group.filter((x) => !x.failed).length >= 3, `${name}, ${key}: fewer than three measured runs`);
  }
  const turns = compare.filter((x) => x.scenario.kind === "crowd").sort((a, b) => a.order - b.order).map((x) => x.scenario.variant);
  expect(turns.join(" ") === "before after after before before after", `the two versions did not take turns: ${turns}`);
  expect(r.tried.requested.buyers === 10_000 && r.clean?.requested.buyers === 10_000, `attempted ${r.tried?.requested.buyers}, clean ${r.clean?.requested.buyers}`);
  for (const x of runs) for (const f of readdirSync(join(published, x.id))) {
    const text = readFileSync(join(published, x.id, f), "utf8");
    expect(!/[A-Z]:[\\/]+Users|\/home\/|postgres:\/\/|Bearer |sessionToken/.test(text), `${x.id}/${f} contains something private`);
  }
  return { runs: runs.length, turns, measuredWithThisSource: runs.every((x) => x.revision === now), sources: [...new Set(runs.map((x) => x.revision))], attempted: r.tried.requested.buyers, clean: r.clean.requested.buyers, predictions: r.judged.map((p) => `${p.id}: ${p.change.toFixed(2)} times, ${p.right ? "right" : "wrong"}`) };
}

export default async function p16() {
  const dir = join(root, ".data", "bench", "gate");
  rmSync(dir, { recursive: true, force: true });
  return gate("P16 measured, and one thing improved", join(root, "evidence", "gates", "p16.json"), async (step) => {
    await step("the tools are here, and both versions build", async () => { await build(); await buildBefore(); return { k6: await k6Version(), difference: onlyJoining() }; });
    await step("nothing heavy, unknown or elsewhere starts", async () => ({
      heavy: await fails("a heavy plan without a yes", () => bench("release"), /--heavy or CONFIRM_HEAVY=1/),
      unknown: await fails("an unknown plan", () => bench("../release", { heavy: true }), /name one of/),
      seed: await fails("another seed", () => run(process.execPath, [join(root, "scripts", "rush.mjs"), "bench", "SEED=7"], { capture: true }), /frozen files made with seed 42/),
      elsewhere: await k6StaysHere(join(dir, "k6")),
    }));
    await step("smoke: every endpoint within its limits, and nothing dropped", async () => {
      const [r] = await bench("smoke", { into: join(dir, "smoke") });
      expect(r.clean, brief(r));
      return Object.fromEntries(Object.entries(r.parts).map(([p, { steps: [s] }]) => [p, { sent: s.sent, dropped: s.dropped, answers: s.answers, p95Ms: Object.values(s.latency)[0].p95Ms }]));
    });
    await step("a generator that cannot keep up, and a limit that is not met, are both said", async () => {
      const r = await endpoint("ask", { into: join(dir, "slow"), set: "gate", order: 1, rates: [3000], seconds: 2, vus: 1, limits: { p95Ms: 0.01 } }), [s] = r.steps ?? [], known = s?.sent + s?.dropped;
      // Too few would be a loss that nobody mentions. k6 stops a moment late, and 30 requests are 10 ms at this rate.
      expect(!r.failed && !r.clean && r.exitCode === 99 && s.dropped > 0 && known >= s.planned - 2 && known <= s.planned + 30 && r.failedThresholds.some((t) => /dropped/.test(t)) && r.failedThresholds.some((t) => /p\(95\)/.test(t)), JSON.stringify([r.failed, r.exitCode, s, r.failedThresholds]));
      return { planned: s.planned, sent: s.sent, notSent: s.dropped, k6: `exit ${r.exitCode}`, failedLimits: r.failedThresholds };
    });
    await step("the report refuses what was invented or changed, and names a wrong prediction", () => reportIsStrict(join(dir, "report")));
    await step("the published runs are complete, took turns, and are what the page says", publishedRuns);
    await step(heavy ? "10,000 buyers now, every one of them checked" : "10,000 buyers now: not asked for, add --heavy", async () => {
      if (!heavy) return "not run. The published runs above are the evidence";
      await preflight(true);
      const r = await crowd("release", { into: join(dir, "release"), set: "gate", order: 1, heavy: true });
      expect(r.clean, brief(r));
      return { run: r.actual.runId, started: r.actual.started, dropped: r.actual.dropped, outcomes: r.actual.outcomes, requests: r.actual.requests, peakInFlight: r.actual.peakInFlight, peakActors: r.actual.peakActors, verdict: r.checked.verdict, checkedInMs: r.checked.tookMs };
    });
    await step("Go tests on real PostgreSQL with the race detector", async () => {
      const names = Object.values(tests).flat(), { raceDetector, output } = await integration({ verbose: true, capture: true, only: `^(${names.join("|")})$`, packages: ["verify", "httpapi", "audience", "manifest"].map((p) => `./internal/${p}`) });
      const logs = join(Instance.test().dir, "logs"); mkdirSync(logs, { recursive: true }); writeFileSync(join(logs, "p16.log"), output);
      for (const name of names) expect(output.includes(`--- PASS: ${name} `), `${name} did not run`);
      return { raceDetector, tests, lines: /(\d+ lines from seed .*)/.exec(output)?.[1] };
    });
    await step("five sabotaged versions are each caught", async () => {
      const results = await mutate("p16");
      expect(results.length === 5 && results.every((r) => r.caught), JSON.stringify(results, null, 2));
      return results;
    });
  });
}
