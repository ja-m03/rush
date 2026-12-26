"use client";
import { type CSSProperties, memo, type PointerEvent, useCallback, useEffect, useMemo, useReducer, useRef, useState } from "react";
import { type Crowd, endings, isUnfinished, type Judged, line, parseCrowd, type Tick, tickAt, soldTwice, verdictWords } from "@/lib/crowd";
import { agree, changeOf, type Names, momentOf } from "@/lib/evidence";
import type { LinkState } from "@/lib/link";
import { crowdResult, type CrowdStatus, followCrowd, seatHistory, sendCrowd, stopCrowd, watchSeats } from "@/lib/live";
import { useLocal } from "@/lib/local";
import { useNear } from "@/lib/near";
import { follow, go, note, NO_SEAT, say, show, useArrivals, useTour } from "@/lib/place";
import { account, at, card, catalog, largest, type Recording, type Timeline } from "@/lib/recording";
import type { Watched } from "@/lib/spectator";
import type { View } from "@/lib/stream";
import { Connection } from "./Connection";
import { Inspector, type Source } from "./Inspector";
import { Origin } from "./Origin";
import { HERO, Room } from "./Room";
import { SeatList } from "./SeatList";
import { Tool } from "./Transport";

// A copy of the page may come without one of them.
const crowds = ([["audience-smoke", "200 buyers"], ["audience-stopped", "Stopped halfway"], ["audience-show", "Full house, 1,500 buyers"]] as const).filter(([name]) => card(name));
const SPEEDS = [0.25, 1, 4] as const;
const many = (n: number) => n.toLocaleString("en");
const seconds = (ms: number) => `${(ms / 1000).toFixed(1)} s`;
const NOBODY: Tick = { atMs: 0, arrived: 0, waiting: 0, shopping: 0, booked: 0, gone: 0 };
const W = 720, H = 180;
const LINES = [["waiting", "Waiting"], ["shopping", "Shopping"], ["booked", "Got a seat"]] as const;

type Recorded = Judged & { recording: Recording };
async function fetchCrowd(name: string): Promise<Recorded> {
  const { recording, trace, report } = await account(name);
  if (!recording.timeline) throw new Error("This recording has no seats.");
  return { ...parseCrowd(trace, report), recording };
}

/** The evidence of a recorded run comes row by row, when somebody asks for a seat. */
const recordedSource = ({ index: { runId }, row }: Recording): Source => ({
  key: runId, live: false,
  async load(seatId) {
    const { changes, evidence, stored } = await row(seatId[0]!), mine = evidence.get(seatId);
    if (!mine) throw new Error(`There is no evidence for ${seatId} in this recording.`);
    const all = (changes.get(seatId) ?? []).map(changeOf);
    agree(all, mine);
    return { changes: all, evidence: mine, raw: { seatId, runId, ...stored.get(seatId) } };
  },
});

/** The seats at a moment. Only the part of the recording with that moment is
 *  loaded, and while it plays also the next one. */
function useSeats(of: Timeline | undefined, elapsedMs: number, playing: boolean): { view?: View; reading?: boolean; problem?: string } {
  const [, again] = useReducer((n: number) => n + 1, 0), last = useRef<{ of: Timeline; view: View }>(undefined);
  const part = of?.partAt(elapsedMs) ?? 0;
  useEffect(() => {
    if (!of) return;
    let over = false;
    const told = () => { if (!over) again(); }, known = of.peek(part);
    if (!known || known instanceof Error) of.load(part).then(told, told);
    if (playing && part + 1 < of.parts) of.load(part + 1).catch(() => {}); // told when it is needed
    return () => { over = true; };
  }, [of, part, playing]);
  if (!of) return {};
  const got = of.peek(part);
  if (got instanceof Error) return { problem: got.message };
  if (!got) return { view: last.current?.of === of ? last.current.view : undefined, reading: true };
  last.current = { of, view: got.seek(elapsedMs) };
  return { view: last.current.view };
}
const nobody: Names = new Map();

const Lines = memo(function Lines({ ticks, end, top }: { ticks: readonly Tick[]; end: number; top: number }) {
  return (
    <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none">
      <path className="crowd-grid" d={`M0,0H${W}M0,${H / 2}H${W}M0,${H}H${W}`} />
      {LINES.map(([k]) => <path key={k} className={`crowd-line is-${k}`} d={line(ticks, k, end, top, W, H)} />)}
    </svg>
  );
});

/** How many people were where, over time. All three lines count people, on one scale. */
function Chart({ ticks, end, moment, onPoint }: { ticks: readonly Tick[]; end: number; moment?: number; onPoint?: (ms: number) => void }) {
  const top = useMemo(() => Math.max(20, Math.ceil(Math.max(...ticks.map((t) => Math.max(t.waiting, t.shopping, t.booked))) / 20) * 20), [ticks]);
  const move = (e: PointerEvent<HTMLDivElement>) => {
    const box = e.currentTarget.getBoundingClientRect();
    onPoint?.(Math.min(Math.max((e.clientX - box.left) / box.width, 0), 1) * end);
  };
  const now = moment === undefined ? ticks.at(-1)! : tickAt(ticks, moment), x = ((moment ?? now.atMs) / end) * 100;
  return (
    <div className="crowd-plot" aria-hidden="true">
      <span className="crowd-top">{top} people</span>
      <div onPointerMove={onPoint && move} onPointerDown={onPoint && move}>
        <Lines ticks={ticks} end={end} top={top} />
        <i className="crowd-now" style={{ left: `${x}%` }} />
        {LINES.map(([k]) => <b key={k} className={`crowd-dot is-${k}`} style={{ left: `${x}%`, top: `${(1 - now[k] / top) * 100}%` }} />)}
      </div>
    </div>
  );
}

function Counts({ now, planned, crowd }: { now: Tick; planned: number; crowd?: Crowd }) {
  return (
    <dl className="line-counts crowd-counts">
      <div><dt>Arrived</dt><dd>{many(now.arrived)} <small>of {many(planned)}</small></dd></div>
      <div className="is-waiting"><dt>Waiting</dt><dd>{now.waiting}</dd></div>
      <div className="is-shopping"><dt>Shopping</dt><dd>{now.shopping}</dd></div>
      <div className="is-booked"><dt>Got a seat</dt><dd>{now.booked} {crowd && <small>of {many(crowd.capacity)}</small>}</dd></div>
      <div><dt>Left without</dt><dd>{now.gone}</dd></div>
    </dl>
  );
}

/** The state of the sale. Each number says what is counted, and the marks are the map's key. */
function Numbers({ waiting, view, twice }: { waiting?: number; view?: View; twice?: number }) {
  const c = view?.counts, size = view?.seats.size.toLocaleString("en");
  const all: [string, string, number | undefined, string][] = [
    ["line", "In line", waiting, "Buyers who, as far as they know, still wait for their turn"],
    ["available", "Free", c?.available, size ? `Of ${size} seats on sale` : "Seats that anybody may claim"],
    ["held", "Held", c?.held, "Set aside for one buyer for a short time. Not sold"],
    ["paying", "Paying", c?.paying, "Waiting for the payment's answer. Not sold"],
    ["sold", "Sold", c?.sold, "Paid for and final, with an order number"],
    ["disputed", "Sold twice", twice, twice === undefined ? "Known only once a separate check has compared all order numbers" : "Seats with more than one order number, counted by a separate check after the run"],
  ];
  return (
    <dl className="numbers">{all.map(([key, name, n, text]) => (
      <div key={key} className={key === "disputed" && n ? "is-bad" : ""}><dt>{key !== "line" && <i className={`seat-cell is-${key}`} aria-hidden="true" />}{name}</dt>
        <dd><b className={n === undefined ? "is-words" : ""}>{n === undefined ? key === "disputed" ? "not checked yet" : "–" : n.toLocaleString("en")}</b><small>{text}</small></dd></div>))}</dl>
  );
}

const asked: Record<string, string> = { join: "Join the line", hold: "Claim a seat", checkout: "Start paying" };
const answers: Record<string, string> = { ok: "yes", refused: "no", busy: "try later" };

/** What does not depend on the moment. It has one mark for each buyer, so it is drawn once and not for every frame. */
const Ends = memo(function Ends({ crowd }: { crowd: Crowd }) {
  return (
    <>
      <h3 className="crowd-how">How it ended for each of the {many(crowd.totals.planned)}</h3>
      <ul className={`crowd-ends ${crowd.totals.planned > 400 ? "is-large" : ""}`}>
        {endings(crowd).map((g) => (
          <li key={g.outcome} className={isUnfinished(g.outcome) ? "is-open" : g.outcome === "booked" ? "is-good" : ""}>
            <span>{g.label}</span><b>{g.actors.length}</b>
            <span className="crowd-cells" aria-hidden="true">{g.actors.map((a) => <i key={a.buyerId} title={`${a.name}, ${a.buyerId}${a.seatId ? `, seat ${a.seatId}` : ""}`} />)}</span>
          </li>))}
      </ul>
      <details className="crowd-speed">
        <summary>How long the service took to answer</summary>
        <div className="scroll" tabIndex={0} role="group" aria-label="Answer times">
          <table>
            <thead><tr><th scope="col">Request</th><th scope="col">Answer</th><th scope="col">Count</th><th scope="col">p50</th><th scope="col">p95</th><th scope="col">p99</th></tr></thead>
            <tbody>{crowd.latency.filter((l) => asked[l.request]).map((l) => (
              <tr key={l.request + l.answer}><td>{asked[l.request]}</td><td>{answers[l.answer] ?? "none"}</td><td>{l.count}</td>{[l.p50Ms, l.p95Ms, l.p99Ms].map((ms, i) => <td key={i}>{ms.toFixed(1)} ms</td>)}</tr>))}</tbody>
          </table>
        </div>
        <p className="legend">Buyers, service and database share one computer, so this is not a benchmark. With fewer than 100 answers, p99 is simply the slowest one.</p>
      </details>
    </>
  );
});

export function Audience() {
  const local = useLocal();
  const tour = useTour(), section = useRef<HTMLElement>(null), [near, come] = useNear(section);
  const [which, setWhich] = useState<string>(crowds[0]?.[0] ?? "");
  const [recorded, setRecorded] = useState<Record<string, Recorded>>({});
  const [live, setLive] = useState<Judged>();
  const [status, setStatus] = useState<CrowdStatus>(); // only while a live crowd is under way
  const [ticks, setTicks] = useState<Tick[]>([]);
  const [asking, setAsking] = useState(false);
  const [problem, setProblem] = useState("");
  const [moment, setMoment] = useState(Infinity);
  const [link, setLink] = useState<LinkState>("connecting");
  const [watched, setWatched] = useState<Watched>();
  const [selected, setSelected] = useState<string | undefined>(HERO), [row, setRow] = useState<string>();
  const [playing, setPlaying] = useState(false), [speed, setSpeed] = useState<number>(1);
  const began = useRef(0); // when the live crowd's clock was at zero
  const underWay = useRef(false), newest = useRef<CrowdStatus>(undefined);

  useEffect(() => {
    if (!near || live || recorded[which]) return;
    let over = false;
    fetchCrowd(which).then((j) => { if (!over) setRecorded((r) => ({ ...r, [which]: j })); }, (e: Error) => {
      if (over) return;
      // The tour goes on with a smaller crowd, and says so.
      const other = catalog.find((c) => c.scene === "crowd" && c.complete && c.name !== which);
      if (tour === 4 && which === largest?.name && other) { go({ tour: 4, run: other.name }, undefined, false); say(`${e.message} This is a smaller recording instead.`); } else setProblem(e.message);
    });
    return () => { over = true; };
  }, [near, which, live, recorded, tour]);

  const wanted = useRef(0);
  useArrivals("crowd", ({ card: c, place, play }) => {
    if (underWay.current) return;
    come(); setLive(undefined); setProblem(""); setWhich(c.name); setPlaying(!!play); setMoment(play ? 0 : place.ms ?? Infinity);
    wanted.current = place.ms ?? 0;
    setSelected(place.seat === NO_SEAT ? undefined : place.seat ?? HERO); setRow(undefined);
    if (!place.tour) show("crowd");
  });

  /** Every piece of news about the crowd ends up here, in whatever order it arrives. */
  const hear = useCallback((s: CrowdStatus) => {
    if (s.service === newest.current?.service && s.seq < newest.current.seq) return;
    newest.current = s;
    if (s.state === "idle" || s.state === "done" || s.state === "failed") {
      if (!underWay.current) return;
      underWay.current = false;
      if (s.state === "done" && s.runId)
        crowdResult(s.runId).then((j) => { setLive(j); setMoment(Infinity); }, (e: Error) => setProblem(e.message)).finally(() => setStatus(undefined));
      else {
        setProblem(s.message ?? "The service was restarted, and the crowd ended with it.");
        setStatus(undefined);
      }
      return;
    }
    if (!underWay.current) { setTicks([]); setPlaying(false); began.current = 0; }
    underWay.current = true;
    if (!began.current && s.now.atMs > 0) began.current = Date.now() - s.now.atMs;
    setStatus(s);
    if (s.now.atMs > 0) setTicks((t) => (t.at(-1)?.atMs === s.now.atMs ? t : [...t, s.now]));
  }, []);
  // A crowd keeps going when the page is reloaded, and is picked up again here.
  useEffect(() => (local ? followCrowd(hear, setLink) : undefined), [local, hear]);

  // The seats have a connection of their own. Drawing waits for the next frame,
  // receiving does not.
  const runId = status ? status.runId : live?.crowd.runId;
  useEffect(() => {
    if (!runId) return;
    let latest: Watched | undefined, frame = 0;
    const stop = watchSeats(runId, (w) => {
      latest = w;
      frame ||= requestAnimationFrame(() => { frame = 0; setWatched(latest); });
    });
    return () => { stop(); cancelAnimationFrame(frame); setWatched(undefined); };
  }, [runId]);

  const act = async (what: () => Promise<CrowdStatus>) => {
    setAsking(true); setProblem("");
    try { hear(await what()); } catch (e) { setProblem((e as Error).message); }
    setAsking(false);
  };

  const shown = live ?? recorded[which], crowd = shown?.crowd;
  const under = !!status, planned = status?.planned || crowd?.totals.planned || 200;
  const recording = live || status ? undefined : recorded[which]?.recording, timeline = recording?.timeline;
  // The crowd's clock starts a moment after the run was created.
  const offset = timeline && crowd ? Date.parse(crowd.recordedAt) - timeline.startedAt : 0;
  // When the last buyer has left, some holds still run out and some payments are still collected.
  const left = crowd?.elapsedMs ?? 0, end = under ? Math.max(8000, status.now.atMs) : crowd ? Math.max(left, timeline ? timeline.elapsedMs - offset : 0) : 1;
  const time = Math.floor(Math.min(moment, end)), last = Math.ceil(end / 100) * 100;
  const now = under ? status.now : crowd ? tickAt(crowd.timeline, time) : NOBODY;
  const drawn = useMemo(() => (under ? (ticks.length ? ticks : [NOBODY]) : crowd && [...crowd.timeline, { ...crowd.timeline.at(-1)!, atMs: end }]), [under, ticks, crowd, end]);
  const words = shown && verdictWords(shown);
  const { view: rebuilt, reading, problem: gap } = useSeats(timeline, offset + time, playing), seats = runId ? watched?.view : rebuilt;
  const start = crowd && !under ? Date.parse(crowd.recordedAt) : began.current;
  const names = useMemo(() => (crowd && !under ? new Map(crowd.actors.map((a) => [a.buyerId.replace(/^buyer-/, ""), a.name])) : nobody), [crowd, under]);
  const twice = useMemo(() => (shown ? soldTwice(shown) : undefined), [shown]);
  const source = useMemo<Source | undefined>(() => (runId ? { key: runId, live: true, load: (id) => seatHistory(runId, id) } : recording && recordedSource(recording)), [runId, recording]);

  // The address of the page says which recording, which moment and which seat.
  const run = recording && which, here = useMemo(() => ({ ms: time, seat: selected ?? NO_SEAT }), [time, selected]);
  useEffect(() => {
    if (!run) return;
    if (wanted.current > end) say(`The link asks for a later moment than this recording has. This is its end, after ${seconds(end)}.`);
    wanted.current = 0;
    note(run, here);
  }, [run, end, here]);
  const touch = () => { follow(run); note(run, here); };
  const choose = (seatId?: string) => { touch(); setSelected(seatId); };

  // Playing follows the clock, not the frames: a slow computer shows fewer
  // moments, never a slower sale.
  const from = useRef(0);
  from.current = time;
  useEffect(() => {
    if (!playing || !crowd) return;
    const began = performance.now(), first = from.current, calm = matchMedia("(prefers-reduced-motion: reduce)").matches;
    let frame = 0, timer: ReturnType<typeof setTimeout> | undefined;
    const next = () => { if (calm) timer = setTimeout(show, 500); else frame = requestAnimationFrame(show); };
    const show = () => {
      const ms = first + (performance.now() - began) * speed;
      if (ms >= end) { setMoment(Infinity); setPlaying(false); } else { setMoment(ms); next(); }
    };
    next();
    return () => { cancelAnimationFrame(frame); clearTimeout(timer); };
  }, [playing, speed, crowd, end]);
  const jump = (ms: number) => { touch(); setPlaying(false); setMoment(Math.max(0, ms)); };
  const beside = (forward: boolean) => { const ms = timeline?.beside(offset + time, forward); jump(ms !== undefined ? ms - offset : forward ? Infinity : 0); }; // before the first change is the start
  const connection = link === "live" && watched ? watched.link : link;
  const phase = { preparing: "Getting ready", running: "Buyers are arriving", draining: "Stopping, open requests may finish", checking: "Checking every buyer" }[status?.state as "running"] ?? "";
  return (
    <section className="how" id="crowd" ref={section} aria-labelledby="crowd-title">
      <h2 id="crowd-title">{crowd ? `${many(planned)} buyers. ${many(crowd.capacity)} seats.` : "A whole crowd"}</h2>
      <p>Simulated buyers arrive over {Math.round((crowd?.limits.arrivalsMs ?? 5000) / 1000)} seconds, most of them after the same rows. What each will do is written down before the run starts: some only look, some change their mind, forget to pay or have their payment declined, and some lose a reply and ask again. Afterwards a separate check compares what every buyer saw with the database.</p>
      {problem && <p role="alert" className="problem">{problem}</p>}
      <div className="line-bar">
        {local && <div className="crowd-do">
              <button type="button" className="primary" onClick={() => { follow(undefined); void act(sendCrowd); }} disabled={under || asking}>{under ? `${phase}…` : live ? "Send 200 more" : "Send 200 buyers"}</button>
              {under && <button type="button" className="quiet" onClick={() => act(stopCrowd)} disabled={asking || status.state !== "running"}>Stop the run</button>}
            </div>}
        {!under && <fieldset className="switch">
              <legend className="sr">Which run</legend>
              {crowds.map(([w, title]) => (
                <label key={w}><input type="radio" name="crowd" checked={!live && which === w} onChange={() => { setLive(undefined); setProblem(""); setWhich(w); setPlaying(false); setMoment(Infinity); follow(w); }} /><span>{title}</span></label>))}
            </fieldset>}
        {crowd && !under && (live || crowd.source === "fixture") && <p className="legend">{live ? "Live, a moment ago on this machine" : "Illustrative fixture"}, {crowd.revision}</p>}
      </div>
      {crowd && run && crowd.source === "measured" && <Origin key={run} name={run} onTouch={touch}
        speed={`Workload ${crowd.manifest.id}: ${many(planned)} buyers for ${many(crowd.capacity)} seats. ${speed === 1 ? "Shown in real time" : speed < 1 ? "Shown 4 times slower" : `Shown ${speed} times faster`}, nothing is skipped.`} />}
      {gap && <p role="alert" className="problem">{gap} The seats at this moment are not known, so none are shown. Other moments may still work.</p>}
      {local && <p className="sr" role="status">{(under || live) && connection === "lost" ? "Connection lost, trying again" : under ? phase : live && words ? `${words.title}. ${words.text}` : ""}</p>}
      <Numbers waiting={drawn && now.waiting} view={seats} twice={under ? undefined : twice?.size} />
      <div className="house">
        <div>
          <Room view={seats} twice={under ? undefined : twice} names={names} selected={selected} row={row} onSelect={choose} onRow={setRow}
            empty={problem || gap ? "Without its recording the room stays empty." : under ? "The doors are about to open." : "Reading the recording…"} />
          {!under && crowd && <div className="crowd-play">
            <div className="tools">
              <Tool icon="reset" label="Back to start" onClick={() => jump(0)} disabled={time <= 0} />
              {timeline && <Tool icon="back" label="Previous change" onClick={() => beside(false)} disabled={time <= 0} />}
              <Tool icon={playing ? "pause" : "play"} label={playing ? "Pause" : "Play the sale"} onClick={() => { touch(); if (!playing && time >= end) setMoment(0); setPlaying(!playing); }} disabled={false} />
              {timeline && <Tool icon="forward" label="Next change" onClick={() => beside(true)} disabled={time >= end} />}
              <Tool icon="end" label="Skip to the end" onClick={() => jump(Infinity)} disabled={time >= end} />
            </div>
            <div className="scrub"><input type="range" min={0} max={last} step={100} value={time >= end ? last : Math.round(time / 100) * 100} aria-label="Time in the crowd"
              aria-valuetext={`${seconds(time)}. ${now.arrived} arrived, ${now.waiting} waiting, ${now.shopping} shopping, ${now.booked} got a seat, ${now.gone} left without.`}
              style={{ "--done": `${(time / end) * 100}%` } as CSSProperties} onChange={(e) => jump(Number(e.target.value))} /></div>
            <time className="play-clock" aria-hidden="true">{seconds(time)}</time>
            <label className="pace"><span className="sr">Playback speed</span><select value={speed} onChange={(e) => setSpeed(Number(e.target.value))}>{SPEEDS.map((s) => <option key={s} value={s}>{s === 1 ? "Real speed" : s < 1 ? "4 times slower" : `${s} times faster`}</option>)}</select></label>
          </div>}
        </div>
        <Inspector seatId={selected} seat={selected ? seats?.seats.get(selected) : undefined} twice={!under && !!selected && twice?.has(selected)} source={source} names={names} start={start}
          until={runId ? Infinity : start + time} onSelect={choose} onTime={runId ? undefined : (e) => jump(momentOf(e, start, offset))} />
      </div>
      {seats && <SeatList view={seats} twice={under ? undefined : twice} names={names} selected={selected} row={row} onSelect={choose} onRow={setRow} />}
      {seats && (runId ? <Connection link={connection} watched={watched} /> : timeline && (
        <p className="legend seats-from">{reading ? "Reading the seats of this moment…" : `Drawn from change ${many(seats.cursor)} of ${many(timeline.total)}, at the same moment as the chart.`} {seats.counts.sold > now.booked && "A seat is sold once it is booked, also if its buyer has not heard yet. "}{end > left && time > left && `The last buyer left after ${seconds(left)}. Until ${seconds(end)} the open holds and payments were settled.`}</p>))}
      {drawn && (
        <div className="crowd">
          <div className="crowd-chart">
            <Counts now={now} planned={planned} crowd={crowd} />
            <time className="crowd-clock">{seconds(under ? now.atMs : time)}</time>
            <Chart ticks={drawn} end={end} moment={under ? undefined : time} onPoint={under ? undefined : jump} />
            {crowd && <p className="legend crowd-note">Counted by what the buyers know. The line holds {crowd.limits.waiting} and {crowd.limits.shopping} may shop, but somebody who was called finds out the next time they ask, so more can believe that they are still waiting.</p>}
          </div>
          {!under && crowd && words && (
            <div className="crowd-verdict">
              <p className={`told is-${words.tone}`}><b>{words.title}</b><span>{words.text}</span></p>
              <p className="legend">{crowd.traffic.requests.toLocaleString("en")} requests, at most {crowd.traffic.peakInFlight} open at once and {crowd.traffic.peakActors} buyers present at once. {crowd.traffic.lostReplies} replies were lost on purpose.</p>
              <p className="files"><a href={live ? `/v1/runs/${crowd.runId}/report` : at(which, "trace.json")}>Every buyer (JSON)</a>{!live && <a href={at(which, "report.json")}>The check (JSON)</a>}</p>
            </div>)}
        </div>)}
      {!under && crowd && <Ends crowd={crowd} />}
    </section>
  );
}
