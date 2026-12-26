// Damages copies of real evidence, one place at a time, and requires that a
// separate program notices, for the right reason. Everything happens on a
// disposable stack. The recordings and the running stack are only read.
import { copyFileSync, cpSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { audience } from "./audience.mjs";
import { buyers } from "./client.mjs";
import { Instance } from "./instance.mjs";
import { bin, build, expect, pgExe, root, run } from "./lib.mjs";

const winner = "(SELECT order_id FROM orders WHERE run_id = :run ORDER BY order_id LIMIT 1)";
const paid = "(SELECT authorization_id FROM settlements WHERE run_id = :run AND kind = 'capture' ORDER BY authorization_id LIMIT 1)";
/** in: which database. wants: the exit code, and the check that has to fail. */
const rows = [
  { category: "receipts", damage: "a second receipt for a sold seat, with another order", in: "rush", exit: 1, wants: "I2",
    sql: `INSERT INTO receipt_ledger SELECT run_id, 'ord_zzzzzzzzzzzzzzzz', seat_id, (SELECT buyer_id FROM buyers b WHERE b.run_id = r.run_id AND NOT EXISTS (SELECT FROM orders o WHERE o.run_id = b.run_id AND o.buyer_id = b.buyer_id) LIMIT 1), issued_at FROM receipt_ledger r WHERE run_id = :run AND order_id = ${winner}` },
  { category: "receipts", damage: "a receipt that is missing", in: "rush", exit: 2, wants: "I3", sql: `DELETE FROM receipt_ledger WHERE run_id = :run AND order_id = ${winner}` },
  { category: "ownership", damage: "an order given to a buyer who never had the seat", in: "rush", exit: 2, wants: "I3",
    sql: `UPDATE orders SET buyer_id = (SELECT buyer_id FROM buyers b WHERE b.run_id = :run AND NOT EXISTS (SELECT FROM orders o WHERE o.run_id = :run AND o.buyer_id = b.buyer_id) LIMIT 1) WHERE run_id = :run AND order_id = ${winner}` },
  { category: "events", damage: "a change of a seat that is missing", in: "rush", exit: 2, wants: "I1",
    sql: "DELETE FROM domain_events WHERE event_id = (SELECT event_id FROM domain_events WHERE run_id = :run AND kind = 'checkout.started' ORDER BY event_id LIMIT 1)" },
  { category: "payments", damage: "a capture the provider does not know", in: "rush_provider", exit: 2, wants: "I4", sql: `DELETE FROM settlements WHERE run_id = :run AND kind = 'capture' AND authorization_id = ${paid}` },
  { category: "payments", damage: "a payment nobody could finish", in: "rush", exit: 2, wants: "I4", unresolved: 1,
    sql: "UPDATE jobs SET state = 'EXHAUSTED', last_error = 'no answer' WHERE operation_key = (SELECT operation_key FROM jobs WHERE run_id = :run AND kind = 'capture' ORDER BY operation_key LIMIT 1)" },
  { category: "attempts", damage: "an attempt to pay that is not on record", in: "rush", exit: 2, wants: "I6",
    sql: "DELETE FROM job_attempts WHERE run_id = :run AND operation_key = (SELECT operation_key FROM job_attempts WHERE run_id = :run ORDER BY operation_key LIMIT 1)" },
  { category: "clock", damage: "a sale after its deadline", in: "rush", exit: 2, wants: "I5",
    sql: "ALTER TABLE reservations DROP CONSTRAINT payment_settled_before_deadline; UPDATE reservations SET closed_at = payment_deadline + interval '1 second' WHERE reservation_id = (SELECT reservation_id FROM orders WHERE run_id = :run ORDER BY order_id LIMIT 1)" },
  { category: "line", damage: "a number in the line that is missing", in: "rush", exit: 2, wants: "I5", sql: "UPDATE queue_entries SET ticket = 100000 WHERE run_id = :run AND ticket = (SELECT max(ticket) - 1 FROM queue_entries WHERE run_id = :run)" },
  { category: "spectators", damage: "a change spectators were never shown", in: "rush", exit: 2, wants: "I7", sql: "DELETE FROM stream_events WHERE run_id = :run AND cursor = (SELECT max(cursor) / 2 FROM stream_events WHERE run_id = :run)" },
  { category: "before a restart", damage: "an order that was replaced later, everywhere", in: "rush", exit: 2, wants: "I6",
    sql: "UPDATE receipt_ledger SET order_id = 'ord_zzzzzzzzzzzzzzzz' WHERE order_id = (SELECT min(order_id) FROM orders WHERE run_id = :run); UPDATE orders SET order_id = 'ord_zzzzzzzzzzzzzzzz' WHERE order_id = (SELECT min(order_id) FROM orders WHERE run_id = :run)" },
  { category: "accounting", damage: "a buyer the crowd's journal does not know", in: "rush", exit: 2, wants: "I8", sql: "INSERT INTO buyers SELECT run_id, 'buyer-extra', 'ZZ', 'Nobody', repeat('0', 64) FROM buyers WHERE run_id = :run LIMIT 1" },
];
const edit = (from, to, change) => { const v = JSON.parse(readFileSync(from, "utf8")); change(v); writeFileSync(to, JSON.stringify(v)); return to; };
const cut = (from, to) => { const t = readFileSync(from, "utf8"); writeFileSync(to, t.slice(0, Math.floor(t.length * 0.8))); return to; };

export async function corrupt() {
  const stack = await Instance.disposable("damage"), files = join(stack.dir, "damaged"), recordings = join(root, "evidence", "recordings");
  const verify = async (args, env = {}) => { const r = await run(bin("verify"), args, { env: { ...stack.toolEnv(), ...env }, capture: true, allow: [0, 1, 2] }); let report = null; try { report = JSON.parse(r.stdout); } catch { /* it refused to look */ } return { code: r.code, report, said: r.stderr.trim() }; };
  const python = async (path) => { const r = await run("python", ["-I", join(root, "scripts", "check_receipts.py"), path], { capture: true, allow: [0, 1, 2] }); return { code: r.code, report: JSON.parse(r.stdout) }; };
  const exported = async (dir) => { const r = await run(bin("export"), ["check", dir], { capture: true, allow: [0, 2] }); return { code: r.code, report: JSON.parse(r.stdout) }; };
  const failing = (r) => (r.report?.invariants ?? [{ id: "", checks: r.report?.checks ?? [] }]).flatMap((v) => v.checks.filter((c) => !c.ok).map((c) => `${v.id || c.id} ${c.label}: ${c.detail}`));
  const results = [], control = [];
  const note = (c, r) => {
    const reasons = failing(r), why = reasons.find((x) => x.startsWith(c.wants)) ?? (c.says && [JSON.stringify(r.report), r.said].find((x) => x?.includes(c.says)));
    const noticed = r.code === c.exit && Boolean(why) && (r.report?.unresolved?.length ?? 0) === (c.unresolved ?? 0);
    results.push({ category: c.category, damage: c.damage, noticed, exitCode: r.code, wanted: c.exit, reason: (why || reasons[0] || r.said || "nothing").slice(0, 300), alsoFailing: reasons.length - (reasons.includes(why) ? 1 : 0), ...(c.unresolved ? { named: r.report?.unresolved } : {}) });
  };
  try {
    await Promise.all([build(), stack.startPostgres()]);
    await stack.migrate();
    await stack.startAll();
    // Two real sales: a crowd with a line, declined and late payments, and a plain one.
    const [{ journal, dir, report }, plain] = await Promise.all([audience(stack, "smoke"), (async () => { const b = await buyers(stack.origin); await b.settled((await b.buy(0, "plain")).checkoutId); await b.hold(1, "rival-hold"); return b.run; })()]);
    expect(report.verdict === "ONE_WINNER", `the sale to damage was not clean: ${report.verdict}`);
    const id = journal.runId, book = join(dir, "journal.json"), kept = join(stack.dir, "kept.json");
    writeFileSync(kept, JSON.stringify((await verify(["keep", id])).report));
    // A real restart in between, then everything that could still write ends.
    await stack.stopAll();
    await stack.stopPostgres("immediate");
    await stack.startPostgres();
    const complete = ["complete", "-journal", book, "-before", kept, id];
    const clean = async (what, r) => { control.push({ what, exitCode: r.code, verdict: r.report?.verdict }); expect(r.code === 0, `${what} is damaged before anybody touched it: ${failing(r)} ${r.said}`); };
    await clean("the crowd's sale, after a database crash, with its journal and its earlier state", await verify(complete));
    await clean("the plain sale", await verify(["complete", plain]));
    const every = await verify(["every", "-journals", dir]);
    await clean("every sale of the stack", { ...every, report: { verdict: `${every.report?.clean} clean, ${every.report?.notClean.length} not` } });
    const alone = await verify(["every"]);
    note({ category: "accounting", damage: "a crowd checked without its journal, which alone knows who never came", exit: 2, wants: "-", says: "I8 Every buyer is accounted for" }, alone);

    const psql = (database, ...sql) => run(pgExe("psql"), ["-Xq", "-v", "ON_ERROR_STOP=1", ...sql.flatMap((s) => ["-c", s]), stack.toolEnv().RUSH_ADMIN_DATABASE_URL.replace("/postgres?", `/${database}?`)], { capture: true });
    const next = rows.entries();
    await Promise.all(Array.from({ length: 3 }, async () => {
      for (const [i, c] of next) {
        const copy = `damaged_${i}`, both = { rush: "RUSH_VERIFY_DATABASE_URL", rush_provider: "RUSH_PROVIDER_VERIFY_DATABASE_URL" };
        for (let tries = 0; ; tries++) // PostgreSQL copies a database only while nobody else is copying it
          try { await psql("postgres", `CREATE DATABASE ${copy} TEMPLATE ${c.in}`); break; } catch (e) { if (tries > 40 || !/being accessed|source database/.test(String(e.output ?? e.message))) throw e; }
        await psql(copy, "SET session_replication_role = replica", ...c.sql.replaceAll(":run", `'${id}'`).split("; "));
        note(c, await verify(complete, { [both[c.in]]: stack.toolEnv()[both[c.in]].replace(`/${c.in}?`, `/${copy}?`) }));
        await psql("postgres", `DROP DATABASE ${copy}`);
      }
    }));

    mkdirSync(files, { recursive: true });
    const at = (name) => join(files, name), actor = (j) => j.actors.find((a) => a.orderId), withJournal = (path) => verify(["complete", "-journal", path, "-before", kept, id]);
    note({ category: "client account", damage: "a buyer who says they got another order", exit: 2, wants: "I3" }, await withJournal(edit(book, at("order.json"), (j) => { actor(j).orderId = "ord_zzzzzzzzzzzzzzzz"; })));
    note({ category: "client account", damage: "a buyer missing from the journal", exit: 2, wants: "I8" }, await withJournal(edit(book, at("missing.json"), (j) => { j.actors.pop(); })));
    note({ category: "client account", damage: "a journal that was cut off", exit: 2, wants: "-", says: "unexpected EOF" }, await withJournal(cut(book, at("cut.json"))));
    note({ category: "client account", damage: "the journal of another run", exit: 2, wants: "-", says: "another run" }, await verify(["complete", "-journal", book, plain]));

    // Recordings: copies of the real ones, checked without a database.
    const copyOf = (name, as) => { cpSync(join(recordings, name), at(as), { recursive: true }); return at(as); };
    await clean("the recording of a crowd", await exported(join(recordings, "audience-smoke")));
    await clean("the recorded duel on RUSH", await python(join(recordings, "duel-protected", "receipts.json")));
    const short = copyOf("audience-smoke", "short"), last = join("stream", readdirSync(join(short, "stream")).sort().at(-1));
    cut(join(recordings, "audience-smoke", last), join(short, last));
    note({ category: "recording", damage: "a file that was cut off", exit: 2, wants: "FILES" }, await exported(short));
    const other = copyOf("audience-smoke", "other"), text = readFileSync(join(other, "trace.json"), "utf8");
    writeFileSync(join(other, "trace.json"), text.replace(/ord_\w{16}/, `ord_${"z".repeat(16)}`));
    note({ category: "recording", damage: "an order that was changed", exit: 2, wants: "FILES" }, await exported(other));
    const race = join(recordings, "duel-baseline");
    note({ category: "recording", damage: "a race with one reply missing", exit: 2, wants: "I8" }, await verify(["trace", edit(join(race, "trace.json"), at("race.json"), (t) => { t.replies.pop(); })]));

    // The other checker, in another language. The unprotected race is its negative control.
    const receipts = join(recordings, "duel-protected", "receipts.json"), judge = (file) => python(file);
    copyFileSync(join(race, "receipts.json"), at("two.json"));
    note({ category: "second checker", damage: "the real race without protection", exit: 1, wants: "-", says: "OVERSOLD" }, await judge(at("two.json")));
    note({ category: "second checker", damage: "a second order for the seat", exit: 1, wants: "-", says: "OVERSOLD" }, await judge(edit(receipts, at("second.json"), (r) => { r.source = "fixture"; Object.assign(r.observations.find((o) => o.status !== "confirmed"), { status: "confirmed", orderId: "ord_zzzzzzzzzzzzzzzz" }); })));
    note({ category: "second checker", damage: "a buyer whose answer is missing", exit: 2, wants: "-", says: "missing a final buyer" }, await judge(edit(receipts, at("one.json"), (r) => { r.source = "fixture"; r.observations = r.observations.filter((o) => o.buyerId === r.buyers[0]); })));
    results.sort((a, b) => a.category.localeCompare(b.category) || a.damage.localeCompare(b.damage));
    return { control, results };
  } finally { await stack.destroy(); }
}
