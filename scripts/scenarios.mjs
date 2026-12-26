// The fault matrix, F01 to F24. Every scenario has a name to call it by, a fixed
// trigger, a pass condition, and leaves what was seen while it ran as a file.
import { existsSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { Instance } from "./instance.mjs";
import { integration } from "./integration.mjs";
import { bin, build, buildCrashWorker, expect, revision, root, run } from "./lib.mjs";
import { recordBaseline } from "./record.mjs";
import { boundaries, killAt, outage, restartApi, shortSettings, sleeper, startFor } from "./recovery.mjs";
import { buildWeb, recordedChecks } from "./web.mjs";

const pages = "./internal/httpapi", rows = "every test has databases of its own, dropped when the test cluster stops";
const processes = "a disposable stack with its own ports and storage, deleted at the end";

/** real: also with real processes that are ended. page: also in a browser. */
export const scenarios = {
  F01: { name: "forced race on the unprotected copy", tests: ["TestF01ForcedRaceIssuesTwoReceipts"], package: "./experiments/baseline", real: "baseline",
    trigger: "Both buyers read C-07 before either writes, held together by a barrier", pass: "Two receipts, and every checker reports the oversell although one seat is occupied" },
  F02: { name: "the same race on RUSH", tests: ["TestF02OneWinnerPerRace"], trigger: "The same two buyers, 20 races over HTTP", pass: "One winner, one SEAT_UNAVAILABLE, one receipt" },
  F03: { name: "a hundred buyers for one seat", tests: ["TestF03OneOfAHundredWins"], trigger: "100 buyers, one seat, immediate checkout, 5 races", pass: "One order, 99 refusals, nobody unaccounted for, no timeout counted as a refusal" },
  F04: { name: "the same claim twenty times", tests: ["TestF04IdenticalCommandsShareOneAnswer"], trigger: "20 copies of one claim at once", pass: "One reservation, one change of the seat, one answer for all" },
  F05: { name: "a key used for another seat", tests: ["TestF05KeyReuseWithAnotherSeatIsRefused"], trigger: "A used key is sent with another seat", pass: "Refused, the first hold unchanged, no hold on the second seat" },
  F06: { name: "a lost reply", tests: ["TestF06LostReplyLeadsToTheSameOrder"], trigger: "The connection is cut after checkout was saved, then the buyer tries again", pass: "The same checkout, one order, one capture" },
  F07: { name: "waiting across the deadline", tests: ["TestF07BlockedRequestsJudgeTheDeadlineWhenTheyGetTheRow", "TestF07CheckoutIsJudgedWhenItGetsTheRow"], trigger: "The seat's row is locked from outside until the hold has run out", pass: "A request that began in time is still judged by the clock when it gets the row" },
  F08: { name: "two sweepers and a new buyer", tests: ["TestF08SweepersAndNewBuyerRaceForAnExpiredHold"], trigger: "Two sweepers and one buyer meet at an expired hold", pass: "The old hold is closed once, the new owner stays" },
  F09: { name: "a declined payment", tests: ["TestF09DeclinedSeatIsSoldToSomebodyElse"], trigger: "The provider declines", pass: "No order and no capture, and the next buyer gets the seat" },
  F10: { name: "a late approval", tests: ["TestF10LateApprovalIsVoidedAndLeavesTheNewOwnerAlone", "TestF10LateApprovalAtEveryStageOfTheNextSale"], trigger: "A's approval arrives when B already has the seat", pass: "A's approval is voided, B is untouched" },
  F11: { name: "repeated and disordered callbacks", tests: ["TestF11RepeatedAndOutOfOrderCallbacks"], trigger: "Payment messages arrive twice, at once and in the wrong order", pass: "Each takes effect once, and no state goes backwards" },
  F12: { name: "worker killed after claiming a job", tests: ["TestAbandonedAttemptsAreFinishedByTheNextWorker"], real: "leased", trigger: "The worker is killed before it asks the provider", pass: "The lease runs out and a new worker finishes the sale" },
  F13: { name: "worker killed after the payment", tests: ["TestAbandonedAttemptsAreFinishedByTheNextWorker"], real: "answered", trigger: "The worker is killed after the provider acted, before RUSH knows", pass: "The retry finds the same payment, one order" },
  F14: { name: "API restarted after a sale", tests: [], real: "restart", trigger: "The API is restarted, then killed together with its database", pass: "Every stored row is the same, and the buyer gets the same order" },
  F15: { name: "Redis lost", tests: ["TestF15PositionsSurviveLosingTheCache", "TestF15UnreachableCacheIsReportedAndIgnored"], trigger: "Redis disappears and comes back empty", pass: "The line goes on in the same order, nobody is called twice, and the service says what is missing" },
  F16: { name: "a spectator comes back", tests: ["TestF16SpectatorsResumeWithoutAGap"], trigger: "A spectator is cut off, misses messages and sees an old one again", pass: "The same seats at the end as were booked" },
  F17: { name: "a spectator stops reading", tests: ["TestF17SpectatorWhoStopsReading"], trigger: "One spectator reads nothing while the sale goes on", pass: "Memory stays bounded, the others and the buyers go on" },
  F18: { name: "a full line", tests: ["TestF18FullLineRefusesTheRest", "TestF18StuckLineDoesNotStopTheSale"], trigger: "More people than the line has places", pass: "The rest is refused clearly, the line stays bounded, the sale goes on" },
  F19: { name: "two runs with the same labels", tests: ["TestF19RunsDoNotInterfere", "TestF19PaymentsOfDifferentRunsStayApart", "TestF19LinesOfDifferentRunsStayApart", "TestF19CachesOfDifferentInstancesStayApart"], trigger: "Two runs use the same seats, buyers and keys at once", pass: "Neither sees anything of the other" },
  F20: { name: "a damaged recording", tests: ["TestF20RecordingIsCheckedWithoutADatabase"], page: "F20", trigger: "A recording is cut off, or an order in it is changed", pass: "The checker rejects it, and the page says the evidence is incomplete" },
  F21: { name: "one buyer, two seats", tests: ["TestF21OneBuyerCannotHoldTwoSeats", "TestF21ExpiredHoldFreesItsBuyerForExactlyOneSeat"], trigger: "One buyer claims two seats at once", pass: "One claim succeeds at most, and one order follows at most" },
  F22: { name: "events saved out of order", tests: ["TestF22LowerEventCommitsAfterAHigherOne"], trigger: "An event with a higher number is saved first", pass: "Both are shown once, each seat's changes in order" },
  F23: { name: "an old worker comes back", tests: ["TestF23ReturningWorkerChangesNothing"], real: "sleeper", trigger: "A worker wakes up after another one has finished its job", pass: "Its answer is refused and nothing changes" },
  F24: { name: "the provider stays down", tests: ["TestF24OutageLeavesAnUnresolvedCaptureUntilReconciled"], real: "outage", trigger: "Every try to collect the money fails", pass: "The payment is named as unresolved, the check fails, and one reconciliation closes it" },
};

export const matrixDir = join(root, "evidence", "scenarios");
const verify = async (stack, ...args) => {
  const { code, stdout } = await run(bin("verify"), args, { env: stack.toolEnv(), capture: true, allow: [0, 1, 2] });
  return { code, report: JSON.parse(stdout) };
};
/** What does not hold, by name. */
export const wrong = (report) => report.invariants.flatMap((v) => v.checks.filter((c) => !c.ok).map((c) => `${v.id}, ${c.label}: ${c.detail}`));

/** The scenarios that need processes, one after the other: they share a worker. */
async function withProcesses(kinds) {
  const found = {}, work = kinds.filter((k) => k !== "baseline");
  const [stack, plain] = [work.length && await Instance.disposable("faults", shortSettings), kinds.includes("baseline") && await Instance.disposable("flaw")];
  const attempt = async (kind, play) => { try { found[kind] = { ok: true, ...(await play()) }; } catch (e) { found[kind] = { ok: false, error: e.message.slice(0, 2000) }; } };
  try {
    await Promise.all([
      plain && attempt("baseline", async () => {
        await plain.startPostgres();
        await plain.migrate();
        await run(bin("baseline"), ["setup"], { env: plain.toolEnv() });
        const dir = join(plain.dir, "race"), out = await recordBaseline(plain, dir);
        const report = JSON.parse(readFileSync(join(dir, "report.json"), "utf8")), t = JSON.parse(readFileSync(join(dir, "trace.json"), "utf8"));
        const failing = report.checks.filter((c) => !c.ok);
        // It has to fail because of the two owners, and for nothing else.
        expect(failing.length === 1 && failing[0].id === "I2" && report.distinctRefs === 2 && t.final.occupiedSeats === 1, JSON.stringify(report));
        return { runs: [out.runId], verdict: report.verdict, expected: "OVERSOLD", receipts: out.orders, seatCountAlone: out.seatCountAlone, failing: failing.map((c) => `${c.id}, ${c.label}: ${c.detail}`),
          checkers: { "ledger query": 1, ...Object.fromEntries(report.crossChecks.map((c) => [c.name, c.exitCode])) }, trace: t.steps };
      }),
      stack && (async () => {
        await startFor(stack, { callbacks: false });
        for (const kind of work)
          await attempt(kind, async () => {
            const play = { sleeper, outage, restart: restartApi }[kind];
            const cases = play ? [await play(stack)] : await killAt(stack, kind);
            // The complete check needs what spectators were shown, and a worker shows it.
            await stack.start("worker");
            const checks = [];
            for (const c of cases) {
              let last;
              for (let i = 0; i < 50 && last?.code !== 0; i++) last = await verify(stack, "complete", c.run);
              expect(last.code === 0, `${c.run}: ${wrong(last.report)}`);
              checks.push({ run: c.run, verdict: last.report.verdict });
            }
            await stack.stop("worker");
            return { how: boundaries[kind] ? `worker killed ${boundaries[kind]}` : kind, runs: cases.map((c) => c.run), completeCheck: checks, trace: cases[0].timeline };
          });
      })(),
    ]);
    return found;
  } finally { await Promise.all([stack && stack.destroy(), plain && plain.destroy()]); }
}

/** Runs the named scenarios and writes one file for each, passed or not. */
export async function play(ids, { dir = matrixDir, race = false } = {}) {
  const unknown = ids.filter((id) => !scenarios[id]);
  if (unknown.length) throw new Error(`no such scenario: ${unknown}. There are F01 to F24`);
  const all = ids.map((id) => ({ id, ...scenarios[id] })), started = new Date().toISOString();
  const names = [...new Set(all.flatMap((s) => s.tests))], packages = [...new Set(all.filter((s) => s.tests.length).map((s) => s.package ?? pages))];
  const kinds = [...new Set(all.map((s) => s.real).filter(Boolean))], page = all.find((s) => s.page)?.page;
  const seen = join(root, ".data", "observed");
  rmSync(seen, { recursive: true, force: true });
  mkdirSync(seen, { recursive: true });
  mkdirSync(dir, { recursive: true });
  await Promise.all([build().then(() => kinds.length && buildCrashWorker()), page && buildWeb()]);
  const [go, real, browser] = await Promise.all([
    names.length ? integration({ race, verbose: true, capture: true, packages, only: `^(${names.join("|")})$`, env: { RUSH_OBSERVE: seen.replaceAll("\\", "/") } }).then((r) => r.output, (e) => e.output ?? e.message) : "",
    kinds.length ? withProcesses(kinds) : {},
    page ? recordedChecks(page).then((r) => ({ ok: true, result: r }), (e) => ({ ok: false, error: e.message })) : null,
  ]);
  const observed = readdirSync(seen).map((f) => JSON.parse(readFileSync(join(seen, f), "utf8"))).sort((a, b) => a.runId.localeCompare(b.runId));
  const rev = await revision(), results = [];
  for (const s of all) {
    const tests = s.tests.map((name) => { const m = new RegExp(`--- (PASS|FAIL|SKIP): ${name} \\(([\\d.]+)s\\)`).exec(go); return { name, result: m?.[1] ?? "did not run", seconds: Number(m?.[2] ?? 0) }; });
    const runs = observed.filter((o) => s.tests.includes(o.test.split("/")[0])).map((o) => ({ runId: o.runId, verdict: o.check.verdict, notHolding: wrong(o.check), unresolved: o.check.unresolved, requests: o.requests.total, changes: o.changes.total, payments: o.payments.total }));
    const main = observed.filter((o) => s.tests[0] === o.test.split("/")[0]).sort((a, b) => (a.check.verdict === "ONE_WINNER" ? 0 : 1) - (b.check.verdict === "ONE_WINNER" ? 0 : 1))[0];
    const withProcess = s.real ? real[s.real] : null;
    const problems = [...tests.filter((t) => t.result !== "PASS").map((t) => `${t.name}: ${t.result}`), ...(withProcess && !withProcess.ok ? [withProcess.error] : []), ...(s.page && !browser.ok ? [browser.error] : []),
      ...runs.filter((r) => r.verdict === "OVERSOLD").map((r) => `${r.runId} was oversold`), ...(main || withProcess?.trace ? [] : ["nothing was observed"])];
    const result = { schema: 1, id: s.id, name: s.name, command: `rush scenario ${s.id}`, source: "measured", revision: rev, startedAt: started, trigger: s.trigger, passCondition: s.pass,
      cleanup: [s.tests.length && rows, s.real && processes].filter(Boolean).join("; "), passed: !problems.length, problems, tests, ...(s.page ? { browser } : {}), ...(withProcess ? { processes: withProcess } : {}),
      runs: runs.slice(0, 30), runsInAll: runs.length, ...(main ? { observed: main } : {}) };
    writeFileSync(join(dir, `${s.id}.json`), JSON.stringify(result, null, 1) + "\n");
    results.push(result);
  }
  return results;
}

/** One line each, and by name whatever is not clean. There is no rate in here. */
export function matrix(results) {
  // A test may stop before its sale is over. Those runs are listed, not hidden.
  const open = results.flatMap((r) => r.runs.filter((x) => x.verdict !== "ONE_WINNER").map((x) => ({ scenario: r.id, ...x })));
  return {
    schema: 1, source: "measured", revision: results[0]?.revision, failed: results.filter((r) => !r.passed).map((r) => ({ id: r.id, problems: r.problems })),
    missing: Object.keys(scenarios).filter((id) => !results.some((r) => r.id === id)),
    scenarios: results.map((r) => ({ id: r.id, name: r.name, command: r.command, artifact: `evidence/scenarios/${r.id}.json`, passed: r.passed, tests: r.tests.map((t) => t.name), runs: r.runsInAll, ...(r.processes ? { processes: r.processes.runs } : {}), ...(r.browser ? { browser: r.browser.result } : {}) })),
    runsLeftUnfinishedByTheirTest: open.map(({ scenario, runId, verdict, notHolding, unresolved }) => ({ scenario, runId, verdict, notHolding, unresolved })),
  };
}
export const stored = () => Object.keys(scenarios).filter((id) => existsSync(join(matrixDir, `${id}.json`))).map((id) => JSON.parse(readFileSync(join(matrixDir, `${id}.json`), "utf8")));
