import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { audience } from "../audience.mjs";
import { lateSale } from "../client.mjs";
import { Instance } from "../instance.mjs";
import { integration } from "../integration.mjs";
import { build, expect, freePort, gate, get, root, run, sleep } from "../lib.mjs";
import { mutate } from "../mutate.mjs";
import { askObservers, observeHere, startObservers, stopObservers, testAlerts } from "../observe.mjs";
import { asked, containers, historyOf, named, programsOf, recordOperations, scrape, scrapeAll, traceOf, view } from "../operations.mjs";
import { buildWeb, dashboardPage, livePage, recordedPage } from "../web.mjs";

const tests = ["TestSeriesDoNotGrowWithBuyers", "TestDelayedPaymentIsFoundByItsTrace", "TestTraceShowsAnAttemptNobodyFinished", "TestReadingCountsWhatWaits", "TestOperationsViewWithoutADatabase", "TestContractMatchesRoutes", "TestUnknownValuesDoNotCreateSeries"];
const until = async (what, ask, seconds = 20) => {
  for (const end = Date.now() + seconds * 1000; ; await sleep(200)) {
    const got = await ask();
    if (got) return got;
    expect(Date.now() < end, `never happened: ${what}`);
  }
};

export default async function p14() {
  let stack, seen;
  try {
    return await gate("P14 operational visibility", join(root, "evidence", "gates", "p14.json"), async (step) => {
      stack = await Instance.disposable("p14", {}, { cache: true });
      const logs = (program) => readFileSync(stack.service(program).log, "utf8").split("\n").filter((l) => l.startsWith("{")).map((l) => JSON.parse(l));
      const gauge = async (name) => (await scrape(stack.origin)).series.get(name);
      let before;
      await step("build, and start an empty stack without any dashboards", async () => {
        await Promise.all([build(), buildWeb(), stack.startPostgres()]);
        await stack.migrate();
        await stack.startAll();
        await until("a first reading", async () => (await gauge("rush_reading_ok")) === 1);
        before = await scrapeAll(stack);
        return { started: ["postgres", "redis", ...Object.keys(programsOf(stack)), "harness"], series: Object.fromEntries(Object.entries(before).map(([k, v]) => [k, v.series.size])) };
      });

      await step("a delayed payment: from the measured chart, to its trace, to the seat", async () => {
        const known = await lateSale(stack.origin, stack.providerOrigin), it = (p) => p.trace === known.trace;
        // It is on the chart before it is over.
        const during = await until("the open payment on the chart", async () => (await view(stack.origin)).payments.find((p) => it(p) && p.state === "open"));
        await known.settled();
        // From here on only what an operator has: the chart says which one to look at.
        const seen = await view(stack.origin), first = seen.payments[0], late = seen.payments.filter((p) => p.tookMs > seen.lateMs);
        expect(seen.paymentsTotal === 24 && late.length === 2 && late.every((p) => p.trace === first.trace), JSON.stringify(late));
        const trace = await traceOf(stack.origin, first.trace), tries = trace.steps.filter((s) => s.what === "attempt");
        const lost = tries.filter((s) => s.result === "no_answer").reduce((n, s) => n + Date.parse(s.endedAt) - Date.parse(s.at), 0);
        const history = await historyOf(stack.origin, trace.runId, trace.seatId), sold = history.events.find((e) => e.kind === "seat.confirmed");
        // And only now it is compared with what the test had known all along.
        expect(first.trace === known.trace && trace.runId === known.run && trace.seatId === known.seat && trace.buyerId === known.buyer && trace.checkoutId === known.checkout, `found ${JSON.stringify(trace)}, wanted ${known.trace} on ${known.seat}`);
        expect(sold.buyerId === known.buyer && sold.holdId === trace.holdId, JSON.stringify(history.events));
        expect(tries.map((s) => s.result).sort().join() === "no_answer,no_answer,settled,settled" && lost >= 4000, JSON.stringify(tries));
        // The same trace is in the logs of all three programs, and the metrics lead to it as well.
        const written = Object.fromEntries(["api", "worker", "provider"].map((p) => [p, logs(p).filter((l) => l.trace === known.trace || l.request === known.trace).length]));
        expect(Object.values(written).every((n) => n > 0), JSON.stringify(written));
        const { series, exemplars } = await scrape(stack.workerOrigin), count = (le) => series.get(`rush_payment_settlement_seconds_bucket{kind="authorize",le="${le}"}`);
        const slow = exemplars.filter((e) => e.series.startsWith("rush_payment_settlement_seconds") && e.seconds > 2);
        expect(count("+Inf") === 12 && count("2.0") === 11 && slow.length && slow.every((e) => e.trace === known.trace), `${count("2.0")} of ${count("+Inf")}, ${JSON.stringify(slow)}`);
        return { chart: { steps: seen.paymentsTotal, late: late.length, openAfterMs: during.tookMs, tookMs: first.tookMs }, trace: first.trace, run: trace.runId, seat: trace.seatId, buyer: trace.buyerId,
          tries: tries.map((s) => `${s.kind} ${s.attempt}: ${s.result} after ${Date.parse(s.endedAt) - Date.parse(s.at)} ms`), logLines: written, prometheusBucket: "11 of 12 within 2 s, the slow one names the trace" };
      });
      await step("browser: the same way with the pointer, by address, and without a database", () => livePage(stack.origin, "operations.live", { RUSH_PROVIDER_URL: stack.providerOrigin }));

      await step("the core demo sells correctly without dashboards, and the number of series stays the same from 200 to 1,500 more buyers", async () => {
        const rows = [];
        const same = async (after) => {
          const now = await scrapeAll(stack), ours = (x) => [...x.series.keys()].filter((k) => k.startsWith("rush_")).sort();
          for (const p of Object.keys(now)) expect(ours(now[p]).join("\n") === ours(before[p]).join("\n"), `${p} ${after}: ${ours(now[p]).length} series, ${ours(before[p]).length} before`);
          const somebody = named(now);
          expect(!somebody.length, `labels that name somebody: ${somebody}`);
          const requests = [...now.api.series].filter(([k]) => k.startsWith("rush_http_requests_total")).reduce((n, [, v]) => n + v, 0);
          rows.push({ after, requests, series: Object.fromEntries(Object.entries(now).map(([k, v]) => [k, ours(v).length])), kB: Object.fromEntries(Object.entries(now).map(([k, v]) => [k, Math.round(v.bytes / 1000)])) });
        };
        await same("a few buyers");
        for (const [preset, heavy] of [["smoke", false], ["show", true]]) {
          const { report } = await audience(stack, preset, { heavy });
          expect(report.verdict === "ONE_WINNER", `${preset}: ${JSON.stringify(report.checks?.filter((c) => !c.ok))}`);
          await same(preset);
        }
        return rows;
      });
      await step("the view is recorded for visitors without a service", () => recordOperations(stack, join(root, "evidence", "operations", "late-payments.json"),
        "A dozen sales with one payment the provider ignored at first, a crowd of 200, then 1,500 buyers for 1,000 seats, some with a provider that was slow or silent on purpose."));

      const shots = join(root, "docs", "images"), firing = async (...names) => { const { alerts } = await askObservers(seen); return names.every((n) => alerts[n] === "firing") && alerts; };
      await step("the real Prometheus and Grafana load the files, and every panel gets its numbers", async () => {
        expect(observeHere(), "Prometheus and Grafana are not here, run: rush bootstrap --observe");
        const alerts = await testAlerts(), idle = { "Waits for rows and connections B": "no connection was waited for", "How late spectators are B": "nobody was watching" };
        seen = await startObservers(stack, { prometheusPort: await freePort(), grafanaPort: await freePort() });
        // They need two readings before anything has a rate, and then something to count.
        const up = await until("three programs up", async () => { const a = await askObservers(seen); return a.targets.length === 3 && a.targets.every((t) => t.health === "up") && a; });
        expect(Object.keys(up.alerts).length === 5 && Object.values(up.alerts).every((s) => s === "inactive") && !up.mayChange, JSON.stringify(up.alerts));
        const { report } = await audience(stack, "smoke");
        expect(report.verdict === "ONE_WINNER", report.verdict);
        const late = await lateSale(stack.origin, stack.providerOrigin);
        await late.settled();
        const a = await until("numbers in the panels", async () => { const a = await askObservers(seen); return a.panels.find((p) => p.panel === "How long payments take" && p.traces.includes(late.trace)) && a.panels.every((p) => p.error || p.series || idle[`${p.panel} ${p.query}`]) && a; }, 40).catch(async (e) => { throw new Error(`${e.message}: ${JSON.stringify((await askObservers(seen)).panels.filter((p) => !p.series && !idle[`${p.panel} ${p.query}`]))}`); });
        expect(a.panels.every((p) => !p.error), JSON.stringify(a.panels.filter((p) => p.error)));
        // The provider fails on purpose. That is not an error of the sale.
        expect(a.panels.find((p) => p.panel === "Errors").latest.every((v) => v === 0), JSON.stringify(a.panels.find((p) => p.panel === "Errors")));
        return { alertTests: alerts, alerts: up.alerts, queries: a.panels.length, withoutNumbers: a.panels.filter((p) => !p.series).map((p) => `${p.panel}: ${idle[`${p.panel} ${p.query}`]}`) };
      });
      await step("browser: from a diamond in the real Grafana to the trace and the seat, and nobody can change it", () =>
        dashboardPage(stack.origin, seen.grafana, { RUSH_PROVIDER_URL: stack.providerOrigin, RUSH_SHOTS: shots }));

      await step("runbook projection lag: without a worker the lag shows, with one it is gone, and nothing was lost", async () => {
        await stack.stop("worker");
        const { bought, b } = await lateSale(stack.origin, stack.providerOrigin, { sales: 3, late: 0, name: "approve" });
        const lag = await until("five seconds of lag", async () => { const { series } = await scrape(stack.origin); return series.get("rush_projection_oldest_waiting_seconds") > 5 && Object.fromEntries(["rush_projection_waiting_events", "rush_projection_oldest_waiting_seconds", 'rush_payment_jobs{state="due"}', "rush_payment_oldest_due_seconds"].map((k) => [k, series.get(k)])); });
        const shown = (await view(stack.origin)).samples.at(-1).database;
        expect(lag["rush_projection_waiting_events"] === 6 && lag['rush_payment_jobs{state="due"}'] === 3 && shown.unshown === 6 && shown.jobsDue === 3, JSON.stringify([lag, shown]));
        const alerts = await until("the alerts", () => firing("ProjectionLag", "DelayedSettlement", "ProgramDown"), 60);
        await stack.start("worker");
        for (const x of bought) await b.settled(x.checkoutId).catch((e) => { throw new Error(`after the worker came back: ${e.message}`); });
        await until("no lag", async () => { const { series } = await scrape(stack.origin); return series.get("rush_projection_waiting_events") === 0 && series.get('rush_payment_jobs{state="due"}') === 0 && series.get("rush_projection_oldest_waiting_seconds") === 0; });
        await until("quiet alerts", async () => Object.values((await askObservers(seen)).alerts).every((s) => s === "inactive"), 40);
        return { ...lag, alerts };
      });
      await step("the dashboards ask only for what exists, every panel is explained, and no core container needs them", async () => {
        const a = asked(await scrapeAll(stack)), c = containers();
        expect(!a.wrong.length && !a.mute.length && a.panels >= 10 && a.rules === 5, JSON.stringify(a, null, 2));
        expect(c.optional.sort().join() === "grafana,prometheus" && !c.leaning.length && !c.unpinned.length && !c.dockerSocket && c.published.every((p) => p.startsWith('"127.0.0.1:') && !p.includes(", ")), JSON.stringify(c));
        for (const l of readFileSync(join(root, "deploy", "prometheus", "rules.yml"), "utf8").matchAll(/runbook: (\S+)/g)) readFileSync(join(root, l[1]));
        return { ...a, core: c.core, optional: c.optional, published: c.published, containersThemselves: "run by `rush gate containers`. Here the same versions ran as programs, with the settings from compose.yaml." };
      });
      await step("Prometheus and Grafana are ended in the middle of a sale, and it sells on", async () => {
        const crowd = audience(stack, "smoke");
        await sleep(1500);
        const stopped = await stopObservers(stack), { report } = await crowd;
        expect(Object.values(stopped).every((s) => s.startsWith("stopped")) && report.verdict === "ONE_WINNER", `${JSON.stringify(stopped)} ${report.verdict}`);
        seen = await startObservers(stack, { prometheusPort: await freePort(), grafanaPort: await freePort() });
        return { ...stopped, sale: report.verdict };
      });
      await step("without PostgreSQL the numbers are missing and not zero", async () => {
        await stack.stopPostgres();
        const series = await until("the reading to be given up", async () => { const { series } = await scrape(stack.origin); return series.get("rush_reading_ok") === 0 && series; });
        const left = [...series.keys()].filter((k) => /^rush_(payment_(jobs|oldest|unresolved)|projection_(waiting|oldest)|line_people)/.test(k)), now = await view(stack.origin);
        expect(!left.length && now.payments === null && now.samples.at(-1).database === null && now.readAt, JSON.stringify([left, now.payments, now.samples.at(-1)]));
        expect((await get(`${stack.origin}/health/live`)).status === 200, "the API died with its database");
        const alerts = await until("the alert", () => firing("ReadingMissing"), 60);
        // For the charts too: a line that ends, not a line at zero.
        const { body } = await get(`${seen.prometheus}/api/v1/query?query=${encodeURIComponent("{__name__=~\"rush_(payment_jobs|payment_oldest_.*|payment_unresolved|line_people)\"}")}`);
        expect(body.status === "success" && !body.data.result.length, JSON.stringify(body.data?.result.slice(0, 3)));
        return { missing: "all database numbers, in Prometheus as well", lastKnown: now.readAt, alerts };
      });
      await stopObservers(stack);
      await stack.stopAll();

      await step("unit tests: nothing unknown becomes zero, where the time went, the recording agrees with its seats", async () => {
        const web = join(root, "web"), { stdout } = await run(process.execPath, [join(web, "node_modules", "vitest", "vitest.mjs"), "run", "tests/operations.test.ts"], { cwd: web, capture: true, env: { NO_COLOR: "1" } });
        return stdout.match(/Tests .*/)[0].replace(/\s+/g, " ");
      });
      await step("browser: the recorded view, keyboard, accessibility, 1440 to 320 pixels", () => recordedPage("operations"));
      await step("Go tests on real PostgreSQL with the race detector", async () => {
        const { raceDetector, output } = await integration({ verbose: true, capture: true, packages: ["metrics", "pulse", "httpapi", "worker", "provider"].map((p) => `./internal/${p}`) });
        const dir = join(Instance.test().dir, "logs");
        mkdirSync(dir, { recursive: true });
        writeFileSync(join(dir, "p14.log"), output);
        for (const name of tests) expect(output.includes(`--- PASS: ${name} `), `${name} did not run`);
        expect(!output.includes("--- SKIP"), "a test was skipped");
        return { raceDetector, tests };
      });
      await step("six sabotaged versions are each caught", async () => {
        const results = await mutate("p14");
        expect(results.length === 6 && results.every((r) => r.caught), JSON.stringify(results, null, 2));
        return results;
      });
    });
  } finally { if (stack) await stopObservers(stack); await stack?.destroy(); }
}
