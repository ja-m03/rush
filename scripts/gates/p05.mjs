import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { Instance } from "../instance.mjs";
import { integration } from "../integration.mjs";
import { build, expect, gate, pgExe, root, run } from "../lib.mjs";
import { mutate } from "../mutate.mjs";

const COPIES = 20, BURST = 400, WINDOW = 64;
const runID = "run_paymentgatep5aa2";
const tests = ["TestDuplicatesShareOneEffect", "TestDuplicatesQueueInsideTheDatabase", "TestLostReplyIsResolvedByLookup",
  "TestTimeoutBeforeProcessingIsNotADecline", "TestLateAnswerGoesFromPendingToFinalOnce", "TestCaptureAndVoidExcludeEachOther",
  "TestKeyBelongsToOneRequest", "TestRequestsAreValidatedAndCarryNoFinancialData", "TestProviderStorageIsAppendOnlyAndSeparate",
  "TestUnclearAnswersAreUnknownNotDeclined"];

/** Sends one request. Null means no usable reply, which is not an outcome. */
async function call(origin, method, path, body) {
  try {
    const r = await fetch(origin + path, { method, body: body && JSON.stringify(body), signal: AbortSignal.timeout(1000) });
    return { status: r.status, text: await r.text() };
  } catch { return null; }
}

const pay = (buyer) => ({ kind: "authorize", paymentId: `payment-${buyer}`, buyerId: buyer, amountMinor: 8500, currency: "USD" });

export default async function p05() {
  let stack;
  try {
    return await gate("P05 synthetic payment provider", join(root, "evidence", "gates", "p05.json"), async (step) => {
      const test = Instance.test();
      stack = await Instance.disposable("p05");
      const at = (key) => `/v1/runs/${runID}/operations/${key}`;
      const send = (key, body) => call(stack.providerOrigin, "PUT", at(key), body);
      const lookup = (key) => call(stack.providerOrigin, "GET", at(key));
      const scenario = async (buyer, name) => {
        const r = await call(stack.providerOrigin, "PUT", `/test/runs/${runID}/buyers/${buyer}/scenario`, { name });
        expect(r?.status === 200, `scenario ${name}: ${JSON.stringify(r)}`);
      };
      const sql = async (text) => (await run(pgExe("psql"), ["-XAtq", "-v", "ON_ERROR_STOP=1", "-c", text,
        stack.toolEnv().RUSH_PROVIDER_VERIFY_DATABASE_URL], { capture: true })).stdout.trim();
      const settled = new Map(); // key -> { body, text }: every final answer anybody was given
      const storm = async (key, body, want) => {
        const replies = await Promise.all(Array.from({ length: COPIES }, () => send(key, body)));
        for (const r of replies) expect(r?.status === 200 && r.text === replies[0].text, `${key}: ${JSON.stringify([r, replies[0]])}`);
        const answer = JSON.parse(replies[0].text);
        expect(!want || answer.status === want, `${key}: ${replies[0].text}`);
        const before = settled.get(key);
        expect(!before || before.text === replies[0].text, `${key} changed: ${replies[0].text}, was ${before?.text}`);
        settled.set(key, { body, text: replies[0].text });
        return answer;
      };

      await step("build, and create an empty disposable stack", async () => {
        await Promise.all([build(), stack.initPostgres(), test.startPostgres()]);
        await stack.startPostgres();
        const { applied } = await stack.migrate();
        await stack.start("provider");
        return applied;
      });
      await step(`each operation sent ${COPIES} times at once`, async () => {
        await scenario("refused", "decline");
        const kept = await storm("authorize-kept", pay("kept"), "approved");
        const given = await storm("authorize-given", pay("given"), "approved");
        await storm("authorize-refused", pay("refused"), "declined");
        await storm("capture-kept", { kind: "capture", authorizationId: kept.authorizationId }, "captured");
        await storm("void-given", { kind: "void", authorizationId: given.authorizationId }, "voided");
        await storm("capture-given", { kind: "capture", authorizationId: given.authorizationId }, "refused");
        return [...settled].map(([key, { text }]) => `${key}: ${JSON.parse(text).status}`);
      });
      await step("a lost reply is resolved by looking up the same operation", async () => {
        const story = [];
        await scenario("unlucky", "lose_first_reply");
        const lose = async (key, body, want) => {
          expect((await send(key, body)) === null, `${key}: the first reply was not lost`);
          const found = await lookup(key);
          expect(found?.status === 200 && JSON.parse(found.text).status === want, `${key}: lookup ${JSON.stringify(found)}`);
          settled.set(key, { body, text: found.text });
          story.push(`${key}: no reply, lookup says ${want}`);
          return JSON.parse(found.text);
        };
        const a = await lose("authorize-unlucky", pay("unlucky"), "approved");
        await lose("capture-unlucky", { kind: "capture", authorizationId: a.authorizationId }, "captured");
        return story;
      });
      await step("a request that timed out unprocessed is unknown, and its retry works", async () => {
        await scenario("ignored", "timeout_first");
        expect((await send("authorize-ignored", pay("ignored"))) === null, "the first request was answered");
        const found = await lookup("authorize-ignored");
        expect(found?.status === 404 && JSON.parse(found.text).code === "OPERATION_NOT_RECORDED", JSON.stringify(found));
        await storm("authorize-ignored", pay("ignored"), "approved");
        return "no reply, lookup says not recorded, retry approved";
      });
      let burst;
      await step(`kill the provider with ${WINDOW} requests always open, then crash PostgreSQL`, async () => {
        const kill = await stack.prepareCrash("provider");
        const waiting = Array.from({ length: BURST }, (_, i) => i).values();
        burst = Array(BURST).fill(undefined); // undefined was never sent, null got no reply
        let answered = 0, killed;
        await Promise.all(Array.from({ length: WINDOW }, async () => {
          for (const i of waiting) {
            if (killed) return;
            burst[i] = await send(`burst-key-${i}`, pay(`burst-${i}`));
            if (burst[i] && ++answered === BURST / 4) killed = kill();
          }
        }));
        const pid = await killed;
        const noReply = burst.filter((r) => r === null).length;
        expect(pid && noReply > 0, `the kill interrupted ${noReply} requests`);
        const stored = Number(await sql(`SELECT count(*) FROM operations WHERE operation_key LIKE 'burst-%'`));
        const cutShort = answered + noReply - stored;
        expect(cutShort > 0, "every open request had already finished, so the kill interrupted no work");
        await stack.stopPostgres("immediate");
        return { killedProcess: pid, answered, noReply, ofThoseStored: stored - answered, ofThoseNotStored: cutShort };
      });
      await step("after the restart, no earlier answer changed", async () => {
        await stack.startPostgres();
        await stack.start("provider");
        for (const [key, { text }] of settled) {
          const found = await lookup(key);
          expect(found?.text === text, `${key}: ${found?.text}, was ${text}`);
        }
        for (const [key, { body }] of [...settled]) await storm(key, body);
        const retried = await Promise.all(burst.map((_, i) => send(`burst-key-${i}`, pay(`burst-${i}`))));
        retried.forEach((r, i) => {
          expect(r?.status === 200 && JSON.parse(r.text).status === "approved", `burst ${i}: ${JSON.stringify(r)}`);
          expect(!(burst[i]?.status === 200) || burst[i].text === r.text, `burst ${i} changed: ${r.text}, was ${burst[i]?.text}`);
        });
        return { repeatedOperations: settled.size, copiesEach: COPIES, burstRetried: retried.length };
      });
      await step("one effect per operation, counted by the read-only role", async () => {
        const n = async (text) => Number(await sql(text));
        const facts = {
          attempts: await n("SELECT count(*) FROM attempts"), operations: await n("SELECT count(*) FROM operations"),
          authorizations: await n("SELECT count(*) FROM authorizations"), captures: await n("SELECT count(*) FROM settlements WHERE kind = 'capture'"),
          voids: await n("SELECT count(*) FROM settlements WHERE kind = 'void'"),
          withoutTheirEffect: await n(`SELECT count(*) FROM operations o WHERE
            (outcome = 'approved') <> EXISTS (SELECT FROM authorizations a WHERE (a.run_id, a.operation_key) = (o.run_id, o.operation_key)) OR
            (outcome IN ('captured', 'voided')) <> EXISTS (SELECT FROM settlements s WHERE (s.run_id, s.operation_key) = (o.run_id, o.operation_key))`),
          endedTwice: await n("SELECT count(*) FROM (SELECT FROM settlements GROUP BY run_id, authorization_id HAVING count(*) > 1) x"),
          paidTwice: await n("SELECT count(*) FROM (SELECT FROM operations WHERE outcome = 'approved' GROUP BY run_id, payment_id HAVING count(*) > 1) x"),
        };
        expect(facts.operations === settled.size + BURST && facts.authorizations === BURST + 4 && facts.captures === 2 && facts.voids === 1 &&
          facts.withoutTheirEffect + facts.endedTwice + facts.paidTwice === 0, JSON.stringify(facts));
        return facts;
      });
      await step("Go tests on real PostgreSQL with the race detector", async () => {
        const { raceDetector, output } = await integration({ verbose: true, capture: true, packages: ["./internal/payment", "./internal/provider", "./internal/config"] });
        mkdirSync(join(test.dir, "logs"), { recursive: true });
        writeFileSync(join(test.dir, "logs", "p05.log"), output);
        expect(!/--- SKIP/.test(output), "a test was skipped");
        for (const name of tests) expect(output.includes(`--- PASS: ${name} `), `${name} did not run`);
        return { raceDetector, tests, notes: [...output.matchAll(/provider_test\.go:\d+: (.*)/g)].map((m) => m[1].trim()) };
      });
      await step("six sabotaged versions are each caught", async () => {
        const results = await mutate("p05");
        expect(results.length === 6 && results.every((r) => r.caught), JSON.stringify(results, null, 2));
        return results;
      });
      await test.stopPostgres();
    });
  } finally {
    await stack?.destroy();
  }
}
