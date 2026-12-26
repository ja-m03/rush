// Every number that README, EVIDENCE and the incident report quote, compared
// with the file it came from. A full round of gates records new ones, and a
// sentence does not change by itself.
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { root } from "./lib.mjs";

const json = (...path) => JSON.parse(readFileSync(join(root, ...path), "utf8"));
const gate = (name) => json("evidence", "gates", `${name}.json`);
const step = (name, label) => { const s = gate(name).steps.find((x) => label.test(x.label)); if (!s) throw new Error(`${name} has no step ${label}`); return s.detail; };
const totals = (name) => json("evidence", "recordings", name, "trace.json").totals;
const n = (value) => Math.round(value).toLocaleString("en-US");

/** The sabotages that each gate reports, all of them caught or not. */
function sabotages() {
  const all = ["p02", "p04", "p05", "p06", "p07", "p08", "p09", "p10", "p11", "p12", "p13", "p14", "p15", "p16", "p19"].flatMap((g) => existsSync(join(root, "evidence", "gates", `${g}.json`)) ? gate(g).steps.filter((s) => /^(?!.*pages made).*sabotag/i.test(s.label)).flatMap((s) => s.detail?.results ?? s.detail ?? []) : []);
  return { caught: all.filter((r) => r.caught).length, all: all.length };
}

/** The recorded double sale, as the rows of the incident report. */
export function baseline() {
  const t = json("evidence", "recordings", "duel-baseline", "trace.json"), ms = (us) => (us / 1000).toFixed(1);
  const words = { "read.sent": "asks for C-07", "read.returned": "is told: free", "write.sent": "books it, without looking again", "reply.received": "is told: confirmed" };
  const rows = t.steps.filter((s) => words[s.kind]).map((s) => { const what = words[s.kind] + (s.kind === "reply.received" ? `, \`${s.ref}\`` : ""), mara = s.buyerId === "buyer-a"; return `| ${ms(s.atUs)} | ${mara ? what : ""} | ${mara ? "" : what} |`; });
  const last = t.steps.find((s) => s.kind === "seat.final");
  rows.push(`| ${ms(last.atUs)} | The seat has one row, one owner, and is counted once | |`);
  const at = (kind, buyer) => t.steps.filter((s) => s.kind === kind && (!buyer || s.buyerId === buyer)).map((s) => s.atUs);
  return { rows, read: `${ms(Math.max(...at("read.returned")))} ms`, write: `${ms(Math.max(...at("write.sent")))} ms`, mara: `${ms(at("reply.received", "buyer-a")[0])} ms`, jonah: `${ms(at("reply.received", "buyer-b")[0])} ms` };
}

/** [document, the sentence as it has to be there now]. */
export function claims() {
  const f18 = step("p08", /F18/), smoke = totals("audience-smoke"), show = totals("audience-show"), stopped = totals("audience-stopped"), b = baseline();
  const seen = step("p10", /102 spectators/), frames = step("p11", /frames/).cases, late = step("p14", /delayed payment: from/), series = step("p14", /number of series/), seq = step("p15", /sequences of holds/), load = json("evidence", "design", "first-load.json").found;
  const redis = Object.fromEntries([...readFileSync(join(root, "evidence", "position-cache", "measurement.txt"), "utf8").matchAll(/^ +(100|1000|10000) \|.*$/gm)].map((m) => { const [, with_, without] = m[0].match(/\d+(?= +\||(?= \/s))/g); return [m[1], with_ / without]; }));
  const steps = [seq.fixed, seq.fresh].map((s) => s.match(/^(\d+) from seed \d+, (\d+) steps$/).slice(1).map(Number)), sum = (i) => n(steps[0][i] + steps[1][i]), s = sabotages(), big = json("evidence", "benchmarks", "runs", "20261226T020803-crowd-release-after", "verification.json");
  const E = "docs/EVIDENCE.md", R = "README.md", I = "docs/INCIDENT.md";
  return [
    [E, `then ${n(f18.answers.joined)} got a ticket, ${n(f18.answers.INTAKE_BUSY + f18.answers.QUEUE_FULL)} were asked to come back`], [E, `in the middle of it took ${n(f18.purchase.ms)} ms`],
    [E, `(${redis[100].toFixed(2)} times the requests per second)`], [E, `For 10,000 it is: ${redis[10000].toFixed(1)} times`],
    [E, `200 buyers for 80 seats: ${smoke.outcomes.booked} got one, ${200 - smoke.outcomes.booked} did not`], [E, `1,500 buyers for 1,000 seats: ${n(show.outcomes.booked)} got one, ${n(1500 - show.outcomes.booked)} did not`],
    [E, `\`INCOMPLETE\`: ${stopped.neverStarted} buyers never arrived, ${stopped.interrupted} were cut off`],
    [E, `half of the ${seen.events} changes arrived within ${n(seen.lagOfTheFirstSpectator.decidedToHereMs.p50)} ms`], [E, `The slowest took ${(seen.lagOfTheFirstSpectator.decidedToHereMs.max / 1000).toFixed(1)} s`],
    [E, `at the size of a phone, ${n(frames.find((c) => /phone/.test(c.case)).realSpeed.droppedPercent)}% were`],
    [E, `which one it was: ${(late.chart.tookMs / 1000).toFixed(1)} s, of which ${(Number(/(\d+) ms/.exec(late.tries[0])[1]) / 1000).toFixed(1)} s the provider`],
    [E, `${n(Object.values(series[0].series).reduce((x, y) => x + y))} series after a few buyers`], [E, `${n(series.at(-1).requests)} requests, and no label`],
    [E, `${sum(0)} random sequences with ${sum(1)} steps`], [E, `${s.caught} of ${s.all} sabotaged versions caught`], [R, `${s.caught} of ${s.all} broken versions were caught`],
    [E, `${n(load.phone.total / 1000)} kB. On a simulated slow phone the first step of the race is on the screen after ${(load.phone.medianUsefulMs / 1000).toFixed(1)} s, on a laptop after ${(load.laptop.medianUsefulMs / 1000).toFixed(1)} s`],
    [E, `In a line of ${n(step("p08", /F15/).unchangedRows.tickets)} tickets`], [E, `${step("p13", /F20/) && Object.keys(step("p13", /F20/)).length} of ${Object.keys(step("p13", /F20/)).length} changed copies`], [E, `Every row in ${step("p07", /F14/).comparedTables} tables`],
    [R, `| ${b.read} | Both ask`], [R, `| ${b.write} | Both write`], [R, `| ${b.mara} | Mara is told: confirmed`], [R, `| ${b.jonah} | Jonah is told: confirmed`],
    ...b.rows.map((r) => [I, r]), [big.verdict === "ONE_WINNER" ? R : "nowhere", "10,000 simulated buyers went after 1,000 seats"],
  ];
}

export function claimsCheck() {
  const problems = [], texts = new Map(); let all = [];
  try { all = claims(); } catch (error) { problems.push(`the evidence cannot be read: ${error.message}`); }
  for (const [doc, says] of all) {
    if (!texts.has(doc)) texts.set(doc, existsSync(join(root, doc)) ? readFileSync(join(root, doc), "utf8") : "");
    if (!texts.get(doc).includes(says)) problems.push(`${doc} does not say "${says}"`);
  }
  return { rule: "every quoted number is the one in its file", ok: !problems.length, found: `${all.length} sentences`, problems };
}
