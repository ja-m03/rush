"use client";
import { useCallback, useEffect, useRef, useState } from "react";
import { answered, asked, type Busy, drills, endOf, ends, faults, type Name, parseDrill, phases, type Played, seatAt, seatStates, type Spec } from "@/lib/drills";
import type { LinkState } from "@/lib/link";
import { drillResult, type DrillStatus, followDrill, startDrill, stopDrill } from "@/lib/live";
import { useLocal } from "@/lib/local";
import { follow, note, say, show, useArrivals } from "@/lib/place";
import { usePlayer } from "@/lib/player";
import { account, at } from "@/lib/recording";
import { Origin } from "./Origin";
import { Programs } from "./Programs";
import { Said } from "./Said";
import { Transport } from "./Transport";

const runOf = (name: Name) => `drills/${name}`;
const file = (name: Name, f: "trace" | "report") => at(runOf(name), `${f}.json`);
const REST_MS = 1100; // the service wants a second between two experiments

async function recording(name: Name): Promise<Played> {
  const { trace, report } = await account(runOf(name));
  return parseDrill(trace, report, name);
}

/** from is the step to begin with, standing still. Without one it plays. */
type Shown = Played & { live: boolean; from?: number };

function Told({ of }: { of: Shown }) {
  const { drill, check } = of, end = endOf(of);
  return (
    <div className={`drill-end is-${end}`}>
      <p className="drill-verdict"><b>{ends[end].name}</b><span>{ends[end].means}</span></p>
      {drill.promises.length > 0 && <ul className="checks">{drill.promises.map((p) => (
        <li key={p.id} className={p.ok ? "is-ok" : "is-failed"}><b>{p.ok ? "Yes" : "No"}</b><span>{p.label}</span><small>{p.found}</small></li>))}</ul>}
      <p className="legend">Separate check of both databases: {check.verdict === "ONE_WINNER" ? `passed, ${check.checks.length} rules` : drill.stopped ? "nothing was sold twice or left open, but there is no complete sale to confirm" : `not passed (${check.verdict})`}.</p>
    </div>
  );
}

function Raw({ of: { drill, live } }: { of: Shown }) {
  const { requests } = drill.evidence;
  return (
    <details className="drill-raw">
      <summary>Raw evidence, {requests.length} requests</summary>
      <div className="scroll" role="region" aria-label="Every request" tabIndex={0}>
        <table>
          <thead><tr><th scope="col">Buyer</th><th scope="col">Request</th><th scope="col">Sent</th><th scope="col">Took</th><th scope="col">Answer</th><th scope="col">Request number</th></tr></thead>
          <tbody>{requests.map((r, i) => (
            <tr key={i}><td>{r.buyer}</td><td>{asked[r.does] ?? r.does}</td><td><code>{r.sentMs.toFixed(1)} ms</code></td><td><code>{(r.endedMs - r.sentMs).toFixed(1)} ms</code></td><td>{r.status > 0 && <code>{r.status}</code>} {answered(r)}</td><td><code>{r.requestId ?? "none"}</code></td></tr>))}</tbody>
        </table>
      </div>
      <p className="files">{live ? <a href={`/v1/runs/${drill.runId}/report`}>Record and check (JSON)</a> : <><a href={file(drill.name, "trace")}>Record (JSON)</a><a href={file(drill.name, "report")}>Check (JSON)</a></>}</p>
      <p className="legend">Run {drill.runId}, source {drill.revision}. Times from the database are matched to the buyers’ clock, to within {drill.clockErrorMs.toFixed(1)} ms.</p>
    </details>
  );
}

function Story({ of, programs, onPrograms }: { of: Shown; programs: boolean; onPrograms: (open: boolean) => void }) {
  const { drill } = of, total = drill.steps.length, run = of.live ? undefined : runOf(drill.name);
  const { applied, playing, play, seek, pause, pace, setPace } = usePlayer(total, 650);
  useEffect(() => {
    if (of.from === undefined) return play();
    seek(of.from);
    if (of.from > total) say(`The link asks for a later step than this recording has. This is its last one, step ${total}.`);
  }, [of, play, seek, total]);
  useEffect(() => note(run, { step: applied }), [run, applied]);
  const touch = () => { follow(run); note(run, { step: applied }); };
  const list = useRef<HTMLOListElement>(null);
  const step = drill.steps[applied - 1], seat = seatStates[seatAt(drill, applied)], done = applied === total;
  const clock = (ms: number) => `${ms.toFixed(drill.tookMs < 1000 ? 1 : 0)} ms`;
  // Only the list scrolls. The page stays where the reader put it.
  useEffect(() => {
    const box = list.current, now = box?.children[Math.max(0, applied - 1)] as HTMLElement | undefined;
    if (box && now) box.scrollTop = now.offsetTop - box.clientHeight / 2 + now.clientHeight / 2;
  }, [applied]);
  return (
    <>
      {of.live || drill.source === "fixture" ? <p className="legend recorded">{of.live ? "Live, a moment ago on this machine" : "Illustrative fixture"}, {drill.revision}</p>
        : <Origin name={runOf(drill.name)} speed="Workload: one seat, one experiment. Shown step by step, not in real time." onTouch={touch} />}
      <Transport name="Steps of the experiment" total={total} applied={applied} playing={playing} clock={clock(step?.atMs ?? 0)} said={step?.text ?? "The start."}
        note={`Slow motion, one step at a time. It really took ${(drill.tookMs / 1000).toFixed(2)} s.`} pace={pace} onPace={setPace} onSeek={(n) => { touch(); seek(n); }} onPlay={() => { touch(); play(applied >= total ? 0 : applied); }} onPause={pause} />
      <p className="sr" role="status">{done ? `${step?.text ?? ""}. ${ends[endOf(of)].name}.` : step?.text}</p>
      <div className="drill-play">
        <ol className="moments drill-steps" ref={list} tabIndex={0} aria-label="What happened">{drill.steps.map((s) => (
          <li key={s.seq} className={`${s.mark ? `is-${s.mark}` : ""} ${s.seq > applied ? "is-later" : ""}`} aria-current={s.seq === applied ? "step" : undefined}>
            <time>{clock(s.atMs)}</time><span><Said>{s.text}</Said>{(s.pid || s.ref) && <small>{s.pid && `process ${s.pid}`}{s.pid && s.ref ? " " : ""}{s.ref && <code>{s.ref}</code>}</small>}</span>
          </li>))}</ol>
        <div>
          <p className="drill-seat"><b><i className={`seat-cell is-${seat.look}`} aria-hidden="true" />{drill.seatId}: {seat.name}</b><span>{seat.means}</span></p>
          {done ? <Told of={of} /> : <p className="ticket-space">The result appears at the last step.</p>}
        </div>
      </div>
      <details className="drill-programs" open={programs} onToggle={(e) => onPrograms(e.currentTarget.open)}>
        <summary>Which programs took part</summary>
        <Programs drill={drill} active={step?.by} />
      </details>
      <Raw of={of} />
    </>
  );
}

export function Drills() {
  const local = useLocal();
  const [chosen, setChosen] = useState<Name>("rivals");
  const [shown, setShown] = useState<Shown>();
  const [status, setStatus] = useState<DrillStatus>(); // only while one is under way
  const [missing, setMissing] = useState<DrillStatus["missing"]>({});
  const [said, setSaid] = useState<string[]>([]);
  const [waiting, setWaiting] = useState(false), [resting, setResting] = useState(false);
  const [problem, setProblem] = useState("");
  const [link, setLink] = useState<LinkState>("connecting");
  const [programs, setPrograms] = useState(false);
  const underWay = useRef(false), newest = useRef<DrillStatus>(undefined), rest = useRef<ReturnType<typeof setTimeout>>(undefined);

  /** Every piece of news ends up here, in whatever order it arrives. */
  const hear = useCallback((s: DrillStatus) => {
    if (s.service === newest.current?.service && s.seq < newest.current.seq) return;
    newest.current = s;
    setMissing(s.missing);
    if (s.state === "idle" || s.state === "done" || s.state === "failed") {
      if (!underWay.current) return;
      underWay.current = false;
      setResting(true);
      rest.current = setTimeout(() => setResting(false), REST_MS);
      if (s.state === "done" && s.runId && s.name)
        drillResult(s.runId, s.name).then((p) => setShown({ ...p, live: true }), (e: Error) => setProblem(e.message)).finally(() => setStatus(undefined));
      else {
        setProblem(s.message ?? "The service was restarted, and the experiment ended with it.");
        setStatus(undefined);
      }
      return;
    }
    if (!underWay.current) { setShown(undefined); setSaid([]); setProblem(""); }
    underWay.current = true;
    if (s.name) setChosen(s.name);
    setStatus(s);
    if (s.doing) setSaid((all) => (all.at(-1) === s.doing ? all : [...all, s.doing!]));
  }, []);
  // It keeps going when the page is reloaded, and is picked up again here.
  useEffect(() => (local ? followDrill(hear, setLink) : undefined), [local, hear]);
  useEffect(() => () => clearTimeout(rest.current), []);

  const act = async (what: () => Promise<void>) => {
    setWaiting(true); setProblem("");
    try { await what(); } catch (e) { setProblem((e as Error).message); }
    setWaiting(false);
  };
  const live = (name: Name) => { follow(undefined); return act(async () => hear(await startDrill(name))); };
  const replay = (name: Name, from?: number) => act(async () => { setShown(undefined); const p = await recording(name); if (!underWay.current) setShown({ ...p, live: false, from }); });
  useArrivals("drill", ({ card, place, play }) => {
    const name = card.name.replace("drills/", "") as Name;
    if (underWay.current) return;
    setChosen(name);
    if (!place.tour) show("break");
    void replay(name, play ? undefined : place.step ?? 0);
  });

  const spec: Spec = drills.find((d) => d.name === chosen)!, why = missing[chosen];
  const canRun = local && !why, busy = !!status, phase = status && phases[status.state as Busy];
  return (
    <section className="how" id="break" aria-labelledby="break-title">
      <h2 id="break-title">Break it on purpose</h2>
      <p>Six ways a sale can go wrong. {local ? "Each button makes a new sale with one seat on this computer and really does it, with real requests to the real services." : "This copy of the page has no services behind it, so each button plays a named recording of a real run. To cause the trouble yourself, "}{!local && <a href="#run">run it on your machine</a>}{!local && "."}</p>
      <div className="faults drills">
        <fieldset disabled={busy || waiting}>
          <legend>What goes wrong</legend>
          {drills.map((d) => (
            <label key={d.name}><input type="radio" name="drill" checked={d.name === chosen} onChange={() => { setChosen(d.name); setShown(undefined); setProblem(""); }} /><span>{d.title}<small>{faults[d.fault]}</small></span></label>))}
        </fieldset>
        <article className="recovered" aria-labelledby="drill-title">
          <p className={`how-made is-${spec.fault}`}>{faults[spec.fault]}</p>
          <h3 id="drill-title">{spec.title}</h3>
          <p><Said>{spec.happens}</Said></p>
          <dl>
            <div><dt>How it is done</dt><dd><Said>{spec.trigger}</Said></dd></div>
            <div><dt>What should happen</dt><dd><Said>{spec.expect}</Said></dd></div>
            {local && <div><dt>Limit</dt><dd>One at a time, {spec.limitMs / 1000} seconds at most. Then it is stopped and tidied up.</dd></div>}
          </dl>
          <div className="drill-do">
            {canRun
              ? <button type="button" className="primary" onClick={() => live(chosen)} disabled={busy || waiting || resting}>{busy ? `${phase!.name}…` : shown?.live ? "Run it again, live" : "Run it live"}</button>
              : <button type="button" className="primary" onClick={() => { follow(runOf(chosen)); void replay(chosen); }} disabled={busy || waiting}>{shown ? "Play the recording again" : "Play the recording"}</button>}
            {busy && <button type="button" className="quiet" onClick={() => act(async () => hear(await stopDrill()))} disabled={waiting || status.state === "draining" || status.state === "checking"}>Stop it</button>}
            {!busy && canRun && <button type="button" className="quiet" onClick={() => { follow(runOf(chosen)); void replay(chosen); }} disabled={waiting}>Play the recording</button>}
            {!busy && shown && <button type="button" className="quiet" onClick={() => { if (!shown.live) { follow(runOf(chosen)); note(runOf(chosen), { step: 0 }); } setShown(undefined); setProblem(""); }}>Reset</button>}
          </div>
          {local && why && <p className="legend">It cannot run live here. {why}</p>}
          {problem && <p role="alert" className="problem">{problem}</p>}
          {busy && (
            <div className="drill-now">
              <p role="status"><b>{phase!.name}</b> {phase!.means}{link === "lost" ? " The connection to the service is lost, trying again." : ""}</p>
              <ol>{said.map((s, i) => <li key={i}>{s}</li>)}</ol>
            </div>)}
          {!busy && !shown && !problem && <p className="legend">Nothing has {canRun ? "run" : "been played"} yet.</p>}
          {shown && !busy && <Story key={shown.drill.runId} of={shown} programs={programs} onPrograms={setPrograms} />}
        </article>
      </div>
    </section>
  );
}
