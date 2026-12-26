import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { buyers } from "../client.mjs";
import { Instance } from "../instance.mjs";
import { integration } from "../integration.mjs";
import { bin, build, expect, gate, pgExe, root, run, sleep } from "../lib.mjs";
import { mutate } from "../mutate.mjs";
import { recordProtected } from "../record.mjs";

const scenarios = {
  "F02, F03": ["TestF02OneWinnerPerRace", "TestF03OneOfAHundredWins"],
  F06: ["TestF06LostReplyLeadsToTheSameOrder"],
  "F07 for checkout": ["TestF07CheckoutIsJudgedWhenItGetsTheRow", "TestPaymentDeadlineIsExactOnEveryPath"],
  F09: ["TestF09DeclinedSeatIsSoldToSomebodyElse"],
  F10: ["TestF10LateApprovalIsVoidedAndLeavesTheNewOwnerAlone", "TestF10LateApprovalAtEveryStageOfTheNextSale"],
  F11: ["TestF11RepeatedAndOutOfOrderCallbacks"],
  "F19 for payments": ["TestF19PaymentsOfDifferentRunsStayApart"],
  "payment jobs": ["TestJobLeases", "TestExhaustedPaymentsStayVisibleAndCanBeReconciled", "TestProviderFaultsEndInOneCapture"],
  "checkout rules": ["TestCheckoutRules", "TestCheckoutRacesCancellation"],
  "database rules": ["TestDatabaseRefusesWhatCheckoutShouldNeverTry"],
  verifier: ["TestVerifierNoticesDamagedSalesAndPayments"],
};

export default async function p06() {
  let stack;
  try {
    return await gate("P06 complete durable checkout", join(root, "evidence", "gates", "p06.json"), async (step) => {
      const test = Instance.test();
      const stories = join(root, "evidence", "payments");
      stack = await Instance.disposable("p06");
      const psql = async (url, text) => (await run(pgExe("psql"), ["-XAtq", "-v", "ON_ERROR_STOP=1", "-c", text, url], { capture: true })).stdout.trim();
      const booked = (text) => psql(stack.toolEnv().RUSH_VERIFY_DATABASE_URL, text);
      const charged = (text) => psql(stack.toolEnv().RUSH_PROVIDER_VERIFY_DATABASE_URL, text);
      const scenario = async (b, i, name) => {
        const r = await fetch(`${stack.providerOrigin}/test/runs/${b.run}/buyers/${b.ids[i]}/scenario`, { method: "PUT", body: JSON.stringify({ name }) });
        expect(r.status === 200, `scenario ${name}: ${r.status}`);
      };
      /** A separate process with read-only access to both databases decides. */
      const verified = async (b, want) => {
        const { code, stdout } = await run(bin("verify"), ["run", b.run], { env: stack.toolEnv(), capture: true, allow: [0, 1, 2] });
        const report = JSON.parse(stdout);
        expect(code === 0 && report.verdict === "ONE_WINNER", stdout);
        for (const [k, v] of Object.entries(want)) expect((report.payments[k] ?? report[k]) === v, `${k} is ${report.payments[k] ?? report[k]}, wanted ${v}`);
        return { run: b.run, verdict: report.verdict, orders: report.distinctRefs, payments: report.payments };
      };
      /** The stored history of one run, with times relative to its first event. */
      const tell = async (b, file, title) => {
        const rows = (await booked(`SELECT round(extract(epoch FROM at - min(at) OVER ()) * 1000) || '|' || what FROM (
            SELECT occurred_at AS at, 1 AS side, seat_version::text AS n, format('booking    %s %s, seat version %s', upper(right(buyer_id, 1)), kind, seat_version) AS what FROM domain_events WHERE run_id = '${b.run}'
            UNION ALL SELECT received_at, 2, a.operation_key, format('answer     %s %s %s by %s: %s', upper(right(c.buyer_id, 1)), j.kind, a.status, a.source, replace(a.effect, '_', ' '))
              FROM payment_answers a JOIN jobs j USING (run_id, operation_key) JOIN checkouts c USING (run_id, checkout_id) WHERE a.run_id = '${b.run}') x ORDER BY at, side, n`)).split(/\r?\n/);
        const lines = rows.map((r) => { const [at, what] = r.split("|"); return `${at.padStart(6)} ms  ${what}`; });
        mkdirSync(stories, { recursive: true });
        writeFileSync(join(stories, file), [title, `Measured by \`rush gate p06\` in run ${b.run}, from the stored events and payment answers.`,
          "One local machine and synthetic payments. The times say nothing about performance.", "", ...lines, ""].join("\n"));
        return lines;
      };

      await step("build, and start API, worker and provider on an empty stack", async () => {
        await Promise.all([build(), stack.initPostgres(), test.startPostgres()]);
        await stack.startPostgres();
        const { applied } = await stack.migrate();
        await stack.startAll();
        return applied;
      });
      await step("F02: two buyers race to a paid order, three separate checks agree", () => recordProtected(stack, join(stack.dir, "duel")));
      await step("F03: a hundred buyers, immediate checkout, five times", async () => {
        const out = [];
        for (let i = 0; i < 5; i++) {
          const { stdout } = await run(bin("sim"), ["-url", stack.origin, "-preset", "collision"], { capture: true });
          out.push(await verified({ run: /run (run_\w+)/.exec(stdout)[1] }, { distinctRefs: 1, authorizations: 1, captures: 1, voids: 0 }));
        }
        return out;
      });
      await step("F06: the checkout is stored, its answer is never read, and the retry finds it", async () => {
        const b = await buyers(stack.origin);
        const held = await b.hold(0, "lost-hold-1");
        await b.checkoutUnheard(0, "lost-pay-1", held.body.holdId);
        const retries = await Promise.all(Array.from({ length: 20 }, () => b.checkout(0, "lost-pay-1", held.body.holdId)));
        const ids = new Set(retries.map((r) => r.body.checkoutId));
        expect(ids.size === 1 && retries.every((r) => r.status === 202 && r.replayed), JSON.stringify(retries.map((r) => [r.status, r.replayed])));
        const v = await b.settled([...ids][0]);
        const mine = await b.order(0); // with nothing but the session
        expect(v.status === "confirmed" && mine.status === 200 && mine.body.orderId === v.orderId, JSON.stringify([v, mine]));
        const late = await b.checkout(0, "lost-pay-1", held.body.holdId);
        expect(late.replayed && late.body.checkoutId === v.checkoutId, "a retry after the sale got something else");
        await b.hold(1, "lost-rival");
        return { retries: retries.length, checkout: v.checkoutId, order: v.orderId, ...await verified(b, { distinctRefs: 1, authorizations: 1, captures: 1 }) };
      });
      await step("F09: a declined seat is bought by somebody else", async () => {
        const b = await buyers(stack.origin, "payments");
        await scenario(b, 0, "decline");
        const first = await b.settled((await b.buy(0, "declined")).checkoutId);
        expect(first.status === "declined" && !first.orderId && first.settlement === "nothing_owed", JSON.stringify(first));
        expect((await b.order(0)).status === 404, "the declined buyer has an order");
        const second = await b.settled((await b.buy(1, "next")).checkoutId);
        expect(second.status === "confirmed" && (await b.seat()).orderId === second.orderId, JSON.stringify(second));
        const story = await tell(b, "declined-then-sold.txt", "F09. A's payment is declined, and B buys the same seat.");
        return { story, ...await verified(b, { distinctRefs: 1, declines: 1, authorizations: 1, captures: 1, voids: 0 }) };
      });
      await step("F10: A's approval arrives after B has bought the seat", async () => {
        const b = await buyers(stack.origin, "late-approval");
        await scenario(b, 0, "answer_late");
        const slow = await b.buy(0, "slow");
        while (Date.now() <= Date.parse(slow.paymentDeadline)) await sleep(20);
        const quick = await b.settled((await b.buy(1, "quick")).checkoutId);
        const before = await b.seat();
        const late = await b.settled(slow.checkoutId);
        const after = await b.seat();
        expect(quick.status === "confirmed" && quick.settlement === "captured", JSON.stringify(quick));
        expect(late.status === "expired" && late.settlement === "voided" && !late.orderId, JSON.stringify(late));
        expect(after.state === "CONFIRMED" && after.orderId === quick.orderId && after.version === before.version, JSON.stringify([before, after]));
        const lateBy = Number(await booked(`SELECT round(extract(epoch FROM a.received_at - o.confirmed_at) * 1000) FROM payment_answers a JOIN orders o USING (run_id)
          WHERE a.run_id = '${b.run}' AND a.operation_key = '${slow.checkoutId}:authorize' AND a.status = 'approved'`));
        expect(lateBy > 0, `A's approval came ${-lateBy} ms before B's order, so this run proves nothing`);
        const story = await tell(b, "late-approval.txt", "F10. A's approval arrives after B's order. It is voided, and B keeps the seat.");
        return { approvalAfterOrderMs: lateBy, story, ...await verified(b, { distinctRefs: 1, authorizations: 2, captures: 1, voids: 1 }) };
      });
      await step("F11: the provider announces every answer three times, with outdated news in between", async () => {
        const b = await buyers(stack.origin, "payments");
        await scenario(b, 0, "shuffled_callbacks");
        const v = await b.settled((await b.buy(0, "shuffled")).checkoutId);
        await b.hold(1, "shuffled-rival");
        const count = () => charged(`SELECT count(*) FROM deliveries WHERE run_id = '${b.run}' AND outcome = 'acknowledged'`).then(Number);
        for (let i = 0; i < 150 && (await count()) < 8; i++) await sleep(50);
        expect((await count()) === 8, `${await count()} of 8 announcements arrived`);
        const kinds = (await b.history()).events.map((e) => e.kind);
        expect(v.status === "confirmed" && kinds.join() === "seat.held,checkout.started,seat.confirmed", `${v.status} ${kinds}`);
        return { announcements: 8, seatChanges: kinds, ...await verified(b, { distinctRefs: 1, authorizations: 1, captures: 1 }) };
      });
      await step("checkout is accepted while the provider, or the worker, is stopped", async () => {
        const out = [];
        for (const program of ["provider", "worker"]) {
          const b = await buyers(stack.origin);
          await stack.stop(program);
          const paying = await b.buy(0, `no-${program}`);
          await sleep(1200);
          const waiting = await b.outcome(paying.checkoutId);
          expect(waiting.status === "pending" && !waiting.orderId, `without the ${program}: ${JSON.stringify(waiting)}`);
          await b.hold(1, `no-${program}-rival`);
          await stack.start(program);
          const v = await b.settled(paying.checkoutId);
          expect(v.status === "confirmed", JSON.stringify(v));
          out.push({ stopped: program, workerAttempts: v.paymentCalls, ...await verified(b, { distinctRefs: 1, authorizations: 1, captures: 1 }) });
        }
        return out;
      });
      await step("over all runs: every order has one capture, every capture an order", async () => {
        const list = async (query, sql) => (await query(sql)).split(/\r?\n/).filter(Boolean).sort();
        const [orders, ledger, captures, open, twice] = await Promise.all([
          list(booked, "SELECT checkout_id || ' ' || authorization_id FROM orders"), booked("SELECT count(DISTINCT order_id) FROM receipt_ledger").then(Number),
          list(charged, `SELECT o.payment_id || ' ' || s.authorization_id FROM settlements s JOIN operations o USING (run_id, operation_key) WHERE s.kind = 'capture'`),
          booked("SELECT count(*) FROM jobs WHERE state <> 'DONE'").then(Number),
          booked("SELECT count(*) FROM (SELECT FROM receipt_ledger GROUP BY run_id, seat_id HAVING count(DISTINCT order_id) > 1) x").then(Number),
        ]);
        expect(orders.length > 0 && orders.join() === captures.join() && ledger === orders.length && open === 0 && twice === 0,
          JSON.stringify({ orders: orders.length, ledger, captures: captures.length, open, twice }));
        return { orders: orders.length, receipts: ledger, captures: captures.length, unfinishedJobs: open, seatsSoldTwice: twice };
      });
      await step("Go tests on real PostgreSQL with the race detector", async () => {
        const { raceDetector, output } = await integration({ verbose: true, capture: true,
          packages: ["booking", "httpapi", "store", "verify", "worker", "payment", "provider", "config", "race", "trace", "manifest"].map((p) => `./internal/${p}`) });
        mkdirSync(join(test.dir, "logs"), { recursive: true });
        writeFileSync(join(test.dir, "logs", "p06.log"), output);
        expect(!/--- SKIP/.test(output), "a test was skipped");
        for (const name of Object.values(scenarios).flat()) expect(output.includes(`--- PASS: ${name} `), `${name} did not run`);
        return { raceDetector, scenarios, notes: [...output.matchAll(/checkout_test\.go:\d+: (.*)/g)].map((m) => m[1].trim()) };
      });
      await step("nine sabotaged versions are each caught", async () => {
        const results = await mutate("p06");
        expect(results.length === 9 && results.every((r) => r.caught), JSON.stringify(results, null, 2));
        return results;
      });
      await test.stopPostgres();
    });
  } finally {
    await stack?.destroy();
  }
}
