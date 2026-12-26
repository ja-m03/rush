"use client";
import { type ReactNode, useEffect, useRef, useState } from "react";
import excerpts from "@/generated/excerpts.json";
import proofs from "@/generated/proofs.json";
import { OUTCOMES, parseCrowd } from "@/lib/crowd";
import type { Drill } from "@/lib/drills";
import { arrived, go, say, stops, useNotice, useRun, useTour } from "@/lib/place";
import { account, at, card, largest } from "@/lib/recording";
import { parseRun, type Step, type Trace } from "@/lib/trace";
import { day, ms } from "@/lib/words";

/** Which part of the page belongs to which stop. */
export const scenes = ["race", "race", "break", "crowd"] as const;
const base = process.env.NEXT_PUBLIC_BASE_PATH ?? "";
const many = (n: number) => n.toLocaleString("en");

/** The two moments at which the database decided. */
export function decisions(t: Trace): { won: Step; lost: Step } | undefined {
  const all = t.steps.filter((s) => s.kind === "claim.decided"), won = all.find((s) => s.outcome === "held"), lost = all.find((s) => s.outcome === "unavailable");
  return won && lost && { won, lost };
}

/** The step at which the second stop pauses: both buyers have heard from the database. */
export async function decided(run: string): Promise<number | undefined> {
  try { const a = await account(run), d = decisions(parseRun(a.trace, a.report).trace); return d && Math.max(d.won.seq, d.lost.seq); } catch { return undefined; /* the race says what is missing */ }
}

/** Goes to a stop, as a visitor asked. */
async function visit(n: number) {
  const { run } = stops[n - 1]!;
  go({ tour: n, run }, n === 4 ? undefined : n === 2 ? (await decided(run)) ?? true : true);
}

export function TourStart() {
  return <button type="button" className="quiet" onClick={() => visit(1)}>Take the tour, about a minute</button>;
}

export function Notice() {
  const text = useNotice();
  return <div role="status">{text && <p className="notice"><span>{text}</span><button type="button" className="quiet" onClick={() => say()}>Close</button></p>}</div>;
}

type Read = { of: string; trace?: unknown; report?: unknown; problem?: string };
function useAccount(name: string | undefined): Read | undefined {
  const [read, setRead] = useState<Read>();
  useEffect(() => {
    if (!name) return;
    let over = false;
    const put = (r: Omit<Read, "of">) => { if (!over) setRead({ of: name, ...r }); };
    account(name).then(put, (e: Error) => put({ problem: e.message }));
    return () => { over = true; };
  }, [name]);
  return read?.of === name ? read : undefined;
}

function Decision({ trace }: { trace: Trace }) {
  const d = decisions(trace), name = (s: Step) => trace.buyers.find((b) => b.buyerId === s.buyerId)?.name;
  if (!d) return <p>This recording does not say who came first.</p>;
  const { won, lost } = d, same = proofs.revision === trace.revision;
  return (
    <>
      <p>It pauses where PostgreSQL decides. {name(won)} got the row of {trace.seatId} first, and that write made it held, version {won.seatVersion}. {name(lost)} waited {ms(lost.rowWaitUs ?? 0)} for the same row, then read that it was held. The second write never happened, so the answer was “unavailable”.</p>
      <div className="tour-proof">
      <pre tabIndex={0} aria-label="The write that won"><code>{excerpts.guard.sql}</code></pre>
      <p className="files"><a href={`${base}/${proofs.implementation.copy}`}>The code, line {excerpts.guard.line}</a><a href={`${base}/${proofs.protected.copy}`}>The test, line {proofs.protected.line}</a>
        <span className="legend">{same ? "Both files are from the source that was recorded." : `Both files are from source ${proofs.revision}. The recording is from ${trace.revision}.`}</span></p>
      </div>
    </>
  );
}

function Lost({ drill }: { drill: Drill }) {
  const tries = drill.evidence.requests.filter((r) => r.does === "checkout"), order = drill.steps.find((s) => s.ref?.startsWith("ord_"))?.ref, paid = drill.steps.filter((s) => s.ref?.startsWith("eff_"));
  return (
    <p>{tries[0]?.buyer} pays, and the connection is cut before the answer arrives. The second try carries the same key. That makes {tries.length} attempts, one order <code>{order}</code> and {paid.length === 1 ? "one collected payment" : `${paid.length} collected payments`}, all simulated. The other five experiments are here too. Try one, the tour waits.</p>
  );
}

function Whole({ read, name }: { read: Read; name: string }) {
  const { crowd: c, checks, verdict } = parseCrowd(read.trace, read.report), t = c.totals, booked = t.outcomes.booked ?? 0;
  const preset = name.replace("audience-", ""), waiting = Math.max(...c.timeline.map((x) => x.waiting));
  const facts: [string, ReactNode][] = [["Different buyers", many(t.planned)], ["Seats sold", `${many(booked)} of ${many(c.capacity)}`], ["Left without one", many(t.planned - booked)], ["Most in line at once", many(waiting)], ["Real time", `${(c.elapsedMs / 1000).toFixed(1)} s`],
    ["Separate check", verdict === "ONE_WINNER" ? `Passed, ${checks.length} rules` : "Not passed"]];
  return (
    <>
      <dl className="tour-facts">{facts.map(([k, v]) => <div key={k}><dt>{k}</dt><dd>{v}</dd></div>)}</dl>
      <p>{name === largest?.name ? "The largest run in this copy of the page" : "A smaller run than the largest one"}, recorded on {day(c.recordedAt)} on one computer. It shows that the booking stays correct, not how fast a real sale would be.</p>
      <details>
        <summary>Inspect this run</summary>
        <p>{verdict === "ONE_WINNER" ? `Every one of the ${many(t.planned)} buyers ended exactly once. ${many(booked)} hold an order, each for another seat, and what they were told is what the database stored.` : "This run is incomplete. The check says what is missing."} Most of the others: {(Object.entries(t.outcomes) as [keyof typeof OUTCOMES, number][]).filter(([o]) => o !== "booked").sort((a, b) => b[1] - a[1]).slice(0, 2).map(([o, n]) => `“${OUTCOMES[o].toLowerCase()}” ${many(n)}`).join(", ")}.</p>
        <p className="files"><a href={at(name, "trace.json")} download>Every buyer (JSON)</a><a href={at(name, "report.json")} download>The check (JSON)</a><a href={at(name, "recording.json")} download>List of all files, with digests</a></p>
        <p>To send the same crowd again on your computer, and to check this recording without a database:</p>
        <pre tabIndex={0} aria-label="Commands"><code>{`node scripts/rush.mjs audience ${preset}${preset === "smoke" ? "" : " --heavy"}\nnode scripts/rush.mjs export check evidence/recordings/${name}`}</code></pre>
      </details>
    </>
  );
}

const titles = ["Two buyers want the same seat", "The same two buyers, with protection", "An answer gets lost", "The whole sale"] as const;

export function Tour() {
  const tour = useTour(), heading = useRef<HTMLHeadingElement>(null), moved = useRef(false);
  const own = tour ? stops[tour - 1]!.run : undefined, now = useRun(), run = tour && now && card(now)?.scene === stops[tour - 1]!.scene ? now : own, read = useAccount(run);
  // After a button, reading goes on at the new stop. After a reload nothing takes the focus.
  useEffect(() => {
    if (!moved.current) return;
    moved.current = false;
    window.scrollTo({ top: 0, behavior: "instant" });
    heading.current?.focus({ preventScroll: true });
  }, [tour]);
  useEffect(() => { if (read) arrived(); }, [read]);
  if (!tour || !run) return null;
  const to = (n: number) => { moved.current = true; void visit(n); };
  const body = () => {
    if (!read) return <p>Reading the recording…</p>;
    if (read.problem) return <p role="alert" className="problem">{read.problem}</p>;
    try {
      switch (tour) {
        case 1: return <p>Both ask for {parseRun(read.trace, read.report).trace.seatId} at nearly the same moment. This booking code looks whether the seat is free, then books it. Watch what each buyer is told at the end.</p>;
        case 2: return <Decision trace={parseRun(read.trace, read.report).trace} />;
        case 3: return run !== own ? <p>This is one of the other experiments. What should happen is written beside it, and what did happen is told at its last step.</p> : <Lost drill={read.trace as Drill} />;
        default: return <Whole read={read} name={run} />;
      }
    } catch (e) { return <p role="alert" className="problem">{(e as Error).message}</p>; }
  };
  return (
    <section className="tour" aria-labelledby="tour-title">
      <p className="legend">Tour, stop {tour} of {stops.length}. Real recordings{card(run) && `, this one from ${day(card(run)!.recordedAt)}`}</p>
      <h2 id="tour-title" ref={heading} tabIndex={-1}>{titles[tour - 1]}</h2>
      <div className="tour-text">{body()}</div>
      <div className="tour-do">
        {tour < stops.length
          ? <button type="button" className="primary" onClick={() => to(tour + 1)}>Next: {stops[tour]!.does[0]!.toLowerCase() + stops[tour]!.does.slice(1)}</button>
          : <button type="button" className="primary" onClick={() => { go({}); window.scrollTo({ top: 0, behavior: "instant" }); }}>See the whole page</button>}
        {tour > 1 && <button type="button" className="quiet" onClick={() => to(tour - 1)}>Back</button>}
        {tour === stops.length ? <button type="button" className="quiet" onClick={() => to(1)}>Start again</button> : <button type="button" className="quiet" onClick={() => go({})}>End the tour</button>}
      </div>
    </section>
  );
}
