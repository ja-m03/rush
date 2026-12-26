"use client";
import { type CSSProperties, type KeyboardEvent, useEffect, useMemo, useRef, useState } from "react";
import { runLive } from "@/lib/live";
import { useLocal } from "@/lib/local";
import { useNear } from "@/lib/near";
import { follow, note, say, show, useArrivals } from "@/lib/place";
import { account, at } from "@/lib/recording";
import { changes, countsAt, ending, over, parseRoom, people, type Person, type Room, toldAt } from "@/lib/waiting";
import { Origin } from "./Origin";

const RUN = "waiting-room";
const PACES = [20, 5, 1] as const; // times slower. Two seconds are too short to watch
const paceWords = (slower: number) => (slower === 1 ? "Shown in real time" : `Shown ${slower} times slower`);
const seconds = (us: number) => `${(us / 1e6).toFixed(2)} s`;
const count = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

async function fetchRoom(): Promise<Room> {
  const { trace, report } = await account(RUN);
  return parseRoom(trace, report);
}

function Track({ of: p, now, end }: { of: Person; now: number; end: number }) {
  const span = (kind: string, from: number, to: number) =>
    now > from && <i className={kind} style={{ left: `${(from / end) * 100}%`, width: `${((Math.min(to, now) - from) / end) * 100}%` } as CSSProperties} />;
  const t = p.ticket;
  return (
    <span className="track" aria-hidden="true">
      {t && span("is-waiting", t.joinedUs, t.calledUs ?? t.closedUs)}
      {t?.calledUs !== undefined && span("is-shopping", t.calledUs, t.closedUs)}
      {p.moments.filter((m) => m.atUs <= now).map((m) => <b key={m.atUs} style={{ left: `${(m.atUs / end) * 100}%` }}>×</b>)}
      {p.sale && now >= p.sale.atUs && <em style={{ left: `${(p.sale.atUs / end) * 100}%` }} />}
    </span>
  );
}

export function WaitingRoom() {
  const local = useLocal();
  const [recorded, setRecorded] = useState<Room>();
  const [live, setLive] = useState<Room>();
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const [now, setNow] = useState(Infinity); // starts with the whole picture
  const [playing, setPlaying] = useState(false);
  const [chosen, setChosen] = useState<string>();
  const [slower, setSlower] = useState<number>(5);
  const section = useRef<HTMLElement>(null), [near, come] = useNear(section);
  const room = live ?? recorded;
  const crowd = useMemo(() => (room ? people(room) : []), [room]);

  useEffect(() => { if (near) fetchRoom().then(setRecorded, (e: Error) => setProblem(e.message)); }, [near]);
  useArrivals("line", ({ place, play }) => {
    come(); setLive(undefined); setPlaying(!!play); setNow(play ? 0 : place.ms === undefined ? Infinity : place.ms * 1000);
    show("line");
    if (place.ms !== undefined) fetchRoom().then((r) => { if (place.ms! > Math.ceil(r.endUs / 1000)) say(`The link asks for a later moment than this recording has. This is its end, after ${seconds(r.endUs)}.`); }, () => {});
  });
  const run = live || !recorded ? undefined : RUN, moment = Math.min(now, room?.endUs ?? 1), place = { ms: Math.ceil(moment / 1000) };
  useEffect(() => note(run, { ms: Math.ceil(moment / 1000) }), [run, moment]);
  const touch = () => { follow(run); note(run, place); };
  useEffect(() => {
    if (!playing || !room) return;
    const end = room.endUs;
    if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) { // one change at a time, nothing glides
      const times = changes(room);
      const timer = setInterval(() => setNow((n) => times.find((t) => t > n) ?? end), 600);
      return () => clearInterval(timer);
    }
    let frame = requestAnimationFrame(function tick(this: void, stamp: number) {
      const step = Math.min(stamp - last, 500) * 1000 / slower;
      last = stamp;
      setNow((n) => Math.min(n + step, end));
      frame = requestAnimationFrame(tick);
    }), last = performance.now();
    return () => cancelAnimationFrame(frame);
  }, [playing, room, slower]);
  useEffect(() => { if (playing && room && now >= room.endUs) setPlaying(false); }, [playing, room, now]);

  const watch = () => { touch(); if (now >= (room?.endUs ?? 0)) setNow(0); setPlaying(true); };
  const open = async () => {
    follow(undefined); setBusy(true); setPlaying(false); setProblem("");
    try {
      const { trace, report } = await runLive("waiting-room");
      setLive(parseRoom(trace, report));
      setNow(0);
      setPlaying(true);
    } catch (e) { setProblem((e as Error).message); }
    setBusy(false);
  };

  const end = room?.endUs ?? 1;
  const last = Math.ceil(end / 25_000) * 25; // the slider moves in steps of 25 ms, and its last one is the end
  const person = crowd.find((p) => p.id === chosen) ?? crowd.find((p) => p.moments.some((m) => m.kind === "jump.refused")) ?? crowd[0];
  // One Tab stop for the whole list. The arrow keys move inside it.
  const pick = (e: KeyboardEvent<HTMLOListElement>) => {
    const from = crowd.findIndex((p) => p === person), last = crowd.length - 1;
    const to = ({ ArrowDown: from + 1, ArrowRight: from + 1, ArrowUp: from - 1, ArrowLeft: from - 1, Home: 0, End: last } as Record<string, number>)[e.key];
    if (to === undefined || e.ctrlKey || e.altKey || e.metaKey) return;
    e.preventDefault();
    const next = to < 0 ? last : to > last ? 0 : to;
    setChosen(crowd[next]!.id);
    e.currentTarget.querySelectorAll("button")[next]!.focus();
  };
  const told = room && person && toldAt(room, person, moment);
  const counts = room && countsAt(room, moment);
  const ended = (s: string) => crowd.filter((p) => p.ticket?.state === s && !p.sale).length;
  const fates = room ? [
    `${count(room.sales.length, "person", "people")} bought a seat`,
    ended("LAPSED") && `${ended("LAPSED")} ran out of time`, ended("LEFT") && `${ended("LEFT")} left`,
    crowd.length - room.sales.length - ended("LAPSED") - ended("LEFT") > 0 && `${crowd.length - room.sales.length - ended("LAPSED") - ended("LEFT")} heard that everything was sold`,
  ].filter(Boolean) : [];
  const fate = fates.length > 1 ? `${fates.slice(0, -1).join(", ")} and ${fates.at(-1)}` : fates[0];
  return (
    <section className="how" id="line" ref={section} aria-labelledby="line-title">
      <h2 id="line-title">{room ? `${crowd.length} people. ${room.seats.length} seats. One line.` : "One line for everybody"}</h2>
      {room && <p>{room.slots} people may shop at a time. Everybody else gets a numbered ticket and is called in that order. Nobody can move up by asking again or by going straight for a seat. In this run {fate}.</p>}
      {problem && <p role="alert" className="problem">{problem}</p>}
      {room && counts && told && person && (
        <>
          <div className="line-bar">
            {live || room.source === "fixture" ? <p className="legend">{live ? "Live, a moment ago on this machine" : "Illustrative fixture"}, {room.revision}. {paceWords(slower)}.</p>
              : <Origin name={RUN} speed={`Workload: ${crowd.length} people for ${room.seats.length} seats. ${paceWords(slower)}.`} onTouch={touch} />}
            {local && <button type="button" className="quiet" onClick={open} disabled={busy}>{busy ? "People are arriving…" : live ? "Open the doors again" : "Open the doors"}</button>}
          </div>
          <div className="line">
            <div className="line-told" role="group" aria-label={`What ${person.name} is told`}>
              <h3>What {person.name} is told</h3>
              <p className={`told is-${told.tone}`}><b>{told.title}</b><span>{told.text}</span>{told.ref && <code>{told.ref}</code>}</p>
            </div>
            <div className="line-chart">
              <dl className="line-counts">
                <div><dt>Waiting</dt><dd>{counts.waiting} <small>of at most {room.waitingLimit}</small></dd></div>
                <div><dt>Shopping</dt><dd>{counts.shopping} <small>of at most {room.slots}</small></dd></div>
                <div><dt>Sold</dt><dd>{counts.sold} <small>of {room.seats.length}</small></dd></div>
              </dl>
              <ol role="radiogroup" aria-label="Whose side to see" onKeyDown={pick}>
                {crowd.map((p) => (
                  <li key={p.id} role="none">
                    <button type="button" role="radio" aria-checked={p === person} tabIndex={p === person ? 0 : -1} onClick={() => setChosen(p.id)}>
                      <span className="who"><b>{p.ticket && moment >= p.ticket.joinedUs ? p.ticket.ticket : "–"}</b> {p.name}</span>
                      <Track of={p} now={moment} end={end} />
                      <span className={`how-ended ${p.sale ? "is-good" : ""}`}>{over(p, moment) || moment >= end ? ending(p) : ""}</span>
                    </button>
                  </li>))}
              </ol>
              <div className="line-time">
                <button type="button" className="quiet" onClick={playing ? () => setPlaying(false) : watch}>{playing ? "Pause" : "Watch"}</button>
                <div className="scrub"><input type="range" min={0} max={last} step={25} value={moment === end ? last : moment / 1000} aria-label="Time in the waiting room"
                  aria-valuetext={`${seconds(moment)}. ${counts.waiting} waiting, ${counts.shopping} shopping, ${counts.sold} sold.`}
                  style={{ "--done": `${(moment / end) * 100}%` } as CSSProperties}
                  onChange={(e) => { touch(); setPlaying(false); setNow(Number(e.target.value) * 1000); }} /></div>
                <time>{seconds(moment)}</time>
                <label className="pace"><span className="sr">Playback speed</span><select value={slower} onChange={(e) => setSlower(Number(e.target.value))}>{PACES.map((p) => <option key={p} value={p}>{paceWords(p).replace("Shown ", "").replace("in real", "Real")}</option>)}</select></label>
              </div>
              <ul className="line-key" aria-label="Key">
                <li><i className="is-waiting" />Waiting</li><li><i className="is-shopping" />Shopping</li><li><em />Order</li><li><b>×</b>Turned away</li>
              </ul>
            </div>
            <div className="line-notes">
              <p className="legend">Choose somebody in the chart to see their side. A ticket number never changes, so it is shown instead of a guess at the time left.</p>
              <p className="legend">A separate check of the database found no one called before somebody in front, and no seat claimed without a turn.</p>
              <p className="files"><a href={live ? `/v1/runs/${room.runId}/report` : at(RUN, "trace.json")}>This run (JSON)</a></p>
            </div>
          </div>
        </>
      )}
    </section>
  );
}
