// Turns the folders of measured runs into tables. It only reads. Every run of
// every set is listed, failed ones too, and a folder that was changed after it
// was written stops the report.
import { createHash } from "node:crypto";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { published, recent } from "./bench.mjs";
import { expect, root } from "./lib.mjs";

export const page = join(root, "docs", "BENCHMARKS.md"), promise = join(root, "evidence", "benchmarks", "prediction.json");
const sha = (data) => createHash("sha256").update(data).digest("hex");
const n = (v, digits = 0) => (Number.isFinite(v) ? v.toLocaleString("en-US", { maximumFractionDigits: digits }) : "none");
const ms = (v) => (!Number.isFinite(v) ? "none" : v < 1000 ? `${n(v, v < 10 ? 1 : 0)} ms` : `${n(v / 1000, 1)} s`);
const median = (values) => { const v = values.filter(Number.isFinite).sort((a, b) => a - b); return v.length ? (v[(v.length - 1) >> 1] + v[v.length >> 1]) / 2 : NaN; };
const spread = (values, show = (v) => n(v)) => { const v = values.filter(Number.isFinite); return v.length < values.length && v.length ? `${show(median(v))}, in ${v.length} of ${values.length} runs` : v.length ? (v.length === 1 ? `${show(v[0])} (one run)` : show(Math.min(...v)) === show(Math.max(...v)) ? show(v[0]) : `${show(median(v))} (${show(Math.min(...v))} to ${show(Math.max(...v))})`) : "none"; };
const table = (head, rows) => [`| ${head.join(" | ")} |`, `| ${head.map(() => "---").join(" | ")} |`, ...rows.map((r) => `| ${r.join(" | ")} |`)].join("\n");

/** Reads the folders. `invented` is for tests of this file, whose numbers nobody measured. */
export function readRuns(dir = published, { invented = false } = {}) {
  return recent(dir).map((id) => {
    const at = join(dir, id), r = JSON.parse(readFileSync(join(at, "run.json"), "utf8"));
    expect(r.id === id && r.schema === 1, `${id} is not a run folder`);
    expect(invented ? r.source === "invented" : r.source === "measured", `${id} says it is ${r.source}, and only measured runs belong here`);
    for (const [file, digest] of Object.entries(r.files ?? {})) expect(existsSync(join(at, file)) && sha(readFileSync(join(at, file))) === digest, `${id}/${file} is not what was measured`);
    return r;
  });
}

const plan = (r) => r.set.replace(/^\S+ /, ""), request = (r, what, answer) => r.requests?.find((l) => l.request === what && l.answer === answer);
/** The runs a table is made of: the newest set of its kind. All others stay in the list at the end. */
const newest = (runs, name) => { const sets = [...new Set(runs.filter((r) => plan(r) === name).map((r) => r.set))].sort(); return runs.filter((r) => r.set === sets.at(-1)); };

/** Everything the before and after comparison says, as numbers. */
export function comparison(runs, name) {
  const set = name ? runs.filter((r) => r.set === name) : newest(runs, "compare"), of = (kind, variant) => set.filter((r) => r.scenario.kind === kind && r.scenario.variant === variant);
  const line = (what, kind, pick, show = (v) => n(v), better = "less") => { const [b, a] = ["before", "after"].map((v) => of(kind, v).map(pick)); return { what, before: b, after: a, change: median(a) / median(b), show, better }; };
  const count = (r, answer) => request(r, "join", answer)?.count ?? 0;
  return { set, lines: {
    ceiling: line("joining alone: joins a second", "endpoint", (r) => r.joined?.perSecond, (v) => n(v), "more"),
    alone95: line("joining alone: p95 of an accepted join", "endpoint", (r) => r.steps?.[0].latency.ok?.p95Ms, ms),
    turned: line("joining alone: sent away at the door", "endpoint", (r) => r.steps?.[0].answers.INTAKE_BUSY ?? 0),
    join50: line("10,000 buyers: join, p50", "crowd", (r) => request(r, "join", "ok")?.p50Ms, ms),
    join95: line("10,000 buyers: join, p95", "crowd", (r) => request(r, "join", "ok")?.p95Ms, ms),
    join99: line("10,000 buyers: join, p99", "crowd", (r) => request(r, "join", "ok")?.p99Ms, ms),
    busy: line("10,000 buyers: told to try joining again", "crowd", (r) => count(r, "busy")),
    hold50: line("10,000 buyers: hold a seat, p50", "crowd", (r) => request(r, "hold", "ok")?.p50Ms, ms),
    ask50: line("10,000 buyers: ask for one's place, p50", "crowd", (r) => request(r, "ask", "ok")?.p50Ms, ms),
    own95: line("10,000 buyers: wait for a connection of the generator before a join, p95", "crowd", (r) => request(r, "join", "ok")?.queuedP95Ms, ms),
    end50: line("10,000 buyers: from planned arrival to a booked seat, p50", "crowd", (r) => r.endToEnd?.booked?.p50Ms, ms),
    sold: line("10,000 buyers: every seat sold after", "crowd", (r) => r.actual?.soldOutAtMs, ms),
    counted: line("10,000 buyers: statements that count the line", "crowd", (r) => r.observed?.statements?.countingTheLine.calls),
    countedMs: line("10,000 buyers: time those statements took", "crowd", (r) => r.observed?.statements?.countingTheLine.runningMs, ms),
  } };
}

/** Holds what was predicted against what was measured. It says "wrong" as readily as "right". */
export function verdicts(lines, prediction) {
  const judge = { ceiling: (p) => [lines.ceiling.change, lines.ceiling.change >= p.atLeast], crowd: (p) => [lines.join50.change, lines.join50.change <= p.atMost], others: (p) => [lines.hold50.change, Math.abs(lines.hold50.change - 1) <= p.within] };
  return prediction.predictions.map((p) => { const [change, right] = judge[p.id](p); return { ...p, change, right }; });
}
const percent = (c) => `${c >= 1 ? "+" : "−"}${n(Math.abs(c - 1) * 100)}%`;

export function render(runs, prediction) {
  const out = [], say = (...lines) => out.push(...lines, ""), crowds = runs.filter((r) => r.scenario.kind === "crowd" && r.scenario.variant !== "before" && !r.failed);
  const largest = (list) => list.reduce((m, r) => (r.requested.buyers >= (m?.requested.buyers ?? 0) ? r : m), null), tried = largest(crowds), clean = largest(crowds.filter((r) => r.clean));
  const last = runs.at(-1);
  if (last) say(`Computer: ${last.machine.cpu}, ${last.machine.logicalCpus} logical CPUs, ${last.machine.memoryGiB} GiB of memory, ${last.machine.os}. Versions: Go ${last.versions.go}, PostgreSQL ${last.versions.postgresql}, Redis ${last.versions.redis}, k6 ${last.versions.k6.replace(/ .*/, "")}. Source: ${[...new Set(runs.map((r) => `\`${r.revision}\``))].join(", ")}.`);
  if (tried) say("### Largest workload", table(["", "buyers", "run", "what happened"], [["attempted", tried], ["verified clean", clean]].map(([k, r]) => (r ? [k, n(r.requested.buyers), `\`${r.id}\``,
    `${n(r.actual.started)} of ${n(r.requested.buyers)} arrived, ${n(r.actual.dropped)} dropped, ${n(r.actual.outcomes.booked)} of ${n(r.requested.seats)} seats booked, ${n(r.actual.requests)} requests, checker: ${r.checked.verdict}`] : [k, "none", "", ""]))),
  "", "These are scheduled buyers, each with a time to arrive. They are not all there at once: the table below has the most that were under way at one moment.");

  const ladder = newest(runs, "ladder").filter((r) => !r.failed);
  if (ladder.length) {
    const rungs = [...new Set(ladder.map((r) => r.scenario.name))].map((k) => ladder.filter((r) => r.scenario.name === k)).sort((a, b) => a[0].requested.buyers - b[0].requested.buyers);
    const row = (what, pick, show) => [what, ...rungs.map((g) => spread(g.map(pick), show))];
    say("### More buyers, everything else the same", table(["median (lowest to highest)", ...rungs.map((g) => `${n(g[0].requested.buyers)} buyers, ${g.length} run${g.length > 1 ? "s" : ""}`)], [
      ["clean", ...rungs.map((g) => `${g.filter((r) => r.clean).length} of ${g.length}`)],
      row("dropped, never started or interrupted", (r) => r.actual.dropped + r.actual.neverStarted + r.actual.interrupted), row("requests without an answer", (r) => r.actual.unanswered),
      row("requests a second, whole run", (r) => r.actual.requestsPerSecond), row("most requests in flight", (r) => r.actual.peakInFlight), row("connections opened", (r) => r.actual.connectionsOpened), row("most buyers under way", (r) => r.actual.peakActors), row("different buyers who got a turn", (r) => r.actual.called),
      row("every seat sold after", (r) => r.actual.soldOutAtMs ?? NaN, ms),
      row("join, p50", (r) => request(r, "join", "ok")?.p50Ms, ms), row("join, p95", (r) => request(r, "join", "ok")?.p95Ms, ms), row("join, p99", (r) => request(r, "join", "ok")?.p99Ms, ms), row("told to try joining again", (r) => request(r, "join", "busy")?.count ?? 0),
      row("hold a seat, p50", (r) => request(r, "hold", "ok")?.p50Ms, ms), row("hold a seat, p95", (r) => request(r, "hold", "ok")?.p95Ms, ms), row("hold refused, seat taken, p95", (r) => request(r, "hold", "refused")?.p95Ms, ms), row("start to pay, p95", (r) => request(r, "checkout", "ok")?.p95Ms, ms),
      row("wait for a turn, p95", (r) => r.waitedOutside.inLine.p95Ms, ms), row("wait until a payment is worked on, p95", (r) => r.waitedOutside.untilPaymentStarted.p95Ms, ms), row("a change until spectators can see it, p95", (r) => r.waitedOutside.untilShown.p95Ms, ms),
      row("database connections of the API in use, at most", (r) => r.observed.pool.peakUsed), row("waits for one of them", (r) => r.observed.pool.waits), row("time spent in those waits", (r) => r.observed.pool.waitedSeconds, (v) => `${n(v, 1)} s`),
      row("wait for one of the generator's own connections, p95 of joins", (r) => request(r, "join", "ok")?.queuedP95Ms, ms), row("generator behind its schedule, at most", (r) => r.actual.latestStartMs, ms), row("generator, CPUs at most", (r) => r.observed.generatorCores?.peak, (v) => n(v, 1)),
      row("PostgreSQL, CPUs at most", (r) => r.observed.cores.postgres?.peak, (v) => n(v, 1)), row("API, CPUs at most", (r) => r.observed.cores.api?.peak, (v) => n(v, 1)), row("whole computer busy, at most", (r) => r.observed.hostBusy.peak * 100, (v) => `${n(v)}%`),
      row("checking afterwards", (r) => r.checked.tookMs, ms),
    ]));
    const top = rungs.at(-1), outcomes = [...new Set(top.flatMap((r) => Object.keys(r.endToEnd)))].sort((a, b) => median(top.map((r) => r.endToEnd[b]?.count ?? 0)) - median(top.map((r) => r.endToEnd[a]?.count ?? 0)));
    say(`### From planned arrival to the end of each buyer's story, ${n(top[0].requested.buyers)} buyers`, table(["ending", "buyers", "p50", "p95", "p99"], outcomes.map((o) => [o.replaceAll("_", " "), spread(top.map((r) => r.endToEnd[o]?.count ?? 0)), ...["p50Ms", "p95Ms", "p99Ms"].map((p) => spread(top.map((r) => r.endToEnd[o]?.[p]), ms))])));
    const share = top.map((r) => (100 * r.observed.statements.planningMs) / (r.observed.statements.planningMs + r.observed.statements.runningMs));
    say(`Planning took ${spread(share, (v) => `${n(v)}%`)} of the time PostgreSQL spent on statements with ${n(top[0].requested.buyers)} buyers: ${spread(top.map((r) => r.observed.statements.planningMs / 1000), (v) => `${n(v)} s`)} for ${spread(top.map((r) => r.observed.statements.plans))} plans.`);
  }

  let judged = [];
  const pairs = [...new Set(runs.filter((r) => plan(r) === "compare").map((r) => r.set))].sort();
  for (const [i, name] of pairs.entries()) { // each time it was compared, also if the times disagree
    const { lines } = comparison(runs, name);
    say(`### Before and after the one change${pairs.length > 1 ? `, comparison ${i + 1} of ${pairs.length}` : ""}`, table(["median (lowest to highest)", `before, ${lines.join50.before.length} runs each`, `after, ${lines.join50.after.length} runs each`, "change"], Object.values(lines).map((l) => [l.what, spread(l.before, l.show), spread(l.after, l.show), Number.isFinite(l.change) ? percent(l.change) : ""])));
    judged = verdicts(lines, prediction);
    say(table(["predicted before measuring", "measured", ""], judged.map((p) => [p.text, percent(p.change), p.right ? "right" : "**wrong**"])));
    const held = (l) => (l.better === "less" ? Math.max(...l.after) < Math.min(...l.before) : Math.min(...l.after) > Math.max(...l.before));
    say(`Every run after the change was better than every run before it in: ${Object.values(lines).filter((l) => held(l)).map((l) => l.what).join("; ") || "nothing"}. Elsewhere the runs overlap, and a difference between the medians may be chance.`);
  }

  const single = newest(runs, "endpoints").filter((r) => !r.failed);
  if (single.length) {
    const rows = [];
    for (const p of [...new Set(single.map((r) => r.scenario.name))].sort()) {
      const g = single.filter((r) => r.scenario.name === p);
      g[0].steps.forEach((s, i) => { const at = g.map((r) => r.steps[i]), main = p === "rivals" ? "SEAT_UNAVAILABLE" : "ok", missed = (x) => (x.answers.no_answer ?? 0) + (x.answers.unexpected ?? 0);
        rows.push([p, n(s.requestedPerSecond), spread(at.map((x) => (x.answers[main] ?? 0) / x.seconds / (p === "claim" ? 2 : 1))), spread(at.map((x) => x.latency[main]?.p50Ms), ms), spread(at.map((x) => x.latency[main]?.p95Ms), ms), spread(at.map((x) => x.latency[main]?.p99Ms), ms), spread(at.map((x) => x.answers.INTAKE_BUSY ?? 0)), spread(at.map((x) => x.dropped)), spread(at.map(missed))]); });
    }
    const about = Object.fromEntries(single.map((r) => [r.scenario.name, r.sends]));
    say("### One kind of request alone, sent by k6", ...Object.entries(about).sort().map(([p, s]) => `- **${p}**: ${s}.`), "", table(["profile", "steps asked for a second", "answered a second", "p50", "p95", "p99", "sent away at the door", "not sent by k6", "no or unexpected answer"], rows),
      "", `k6 had at most ${single[0].workers} workers. "Not sent" means that all of them were waiting for an answer. For rivals, the answer counted is the refusal: one buyer gets the seat.`);
  }

  say("### Every run", "Also those that failed or were not clean. Tables above use the newest set of each kind.", "", table(["run", "set", "order", "clean", "result"], runs.map((r) => [`\`${r.id}\``, r.set, r.order, r.clean ? "yes" : "no",
    r.failed ? `failed: ${r.failed.replace(/\s+/g, " ").slice(0, 160)}` : r.scenario.kind === "crowd" ? `${n(r.actual.started)} arrived, ${n(r.actual.outcomes.booked)} booked, ${r.checked.verdict}` : r.steps.map((s) => `${s.requestedPerSecond}/s: ${s.sent} sent, ${s.dropped} not sent`).join("; ")])));
  return { text: out.join("\n").trimEnd(), judged, tried, clean };
}

const [open, close] = ["<!-- measured: written by `rush bench report`, do not edit -->", "<!-- end of measured -->"];
/** Puts the tables into the page, or with check only says whether they are there already. */
export function report({ check = false } = {}) {
  const old = readFileSync(page, "utf8"), [a, b] = [old.indexOf(open), old.indexOf(close)];
  expect(a >= 0 && b > a, "docs/BENCHMARKS.md has lost the place for its tables");
  const r = render(readRuns(), JSON.parse(readFileSync(promise, "utf8"))), text = `${old.slice(0, a + open.length)}\n\n${r.text}\n\n${old.slice(b)}`;
  if (check) expect(text === old, "docs/BENCHMARKS.md is not what the measured runs say, run: rush bench report");
  else writeFileSync(page, text);
  return r;
}
