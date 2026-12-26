"use client";
import { useMemo, useState } from "react";
import proofs from "@/generated/proofs.json";
import { doing, ending, explain, type Lab as Model, type Mode, NAMES, next, PEOPLE, phases, play as run, type Schedule, schedules, type Who } from "@/lib/lab";
import { usePlayer } from "@/lib/player";
import { Tool } from "./Transport";

const base = process.env.NEXT_PUBLIC_BASE_PATH ?? "";
const letter = (w: Who) => (w === "mara" ? "A" : "B");
const Chip = ({ who }: { who: Who }) => <span className={`chip chip-${letter(who).toLowerCase()}`} aria-hidden="true">{letter(who)}</span>;
const endings = { open: "not over yet", "two-orders": "two orders", "one-order": "one order" } as const;

function Person({ lab, who, onMove }: { lab: Model; who: Who; onMove: () => void }) {
  const { phase } = lab.people[who], act = next(lab, who), disputed = lab.orders.length > 1;
  return (
    <section className={`lab-person is-${phase} ${phase === "order" && disputed ? "is-disputed" : ""} ${lab.last?.who === who ? "is-last" : ""}`} aria-label={NAMES[who]}>
      <h3><Chip who={who} />{NAMES[who]}</h3>
      <p><b>{phases[phase].name}</b> <span>{phases[phase].means(who)}</span></p>
      <button type="button" className="primary" onClick={onMove} disabled={!act}>{act ? `${NAMES[who]} ${doing[act]}` : phase === "in-line" ? "Has to wait" : "Done"}</button>
    </section>
  );
}

function Seat({ lab }: { lab: Model }) {
  const twice = lab.orders.length > 1, look = twice ? "disputed" : lab.seat.owner ? "sold" : "available";
  return (
    <section className="lab-seat" aria-label="The database">
      <h3><i className={`seat-cell is-${look}`} aria-hidden="true" />C-07 in the database</h3>
      <dl>
        <div><dt>Belongs to</dt><dd>{lab.seat.owner ? NAMES[lab.seat.owner] : "nobody"}</dd></div>
        {lab.mode === "protected" && <div><dt>Row is with</dt><dd>{lab.row ? NAMES[lab.row] : "nobody"}</dd></div>}
        <div className={twice ? "is-bad" : ""}><dt>Orders given out</dt><dd>{lab.orders.length}{lab.orders.length > 0 && <small> {lab.orders.map((w) => NAMES[w]).join(" and ")}</small>}</dd></div>
      </dl>
    </section>
  );
}

function Orders({ of, moves, onPick }: { of: Schedule; moves: string; onPick: () => void }) {
  const names = of.moves.map((w) => NAMES[w]).join(", ");
  return (
    <li><button type="button" aria-pressed={of.moves.join() === moves} onClick={onPick} className={of.ending === "two-orders" ? "is-bad" : "is-good"}>
      <span><span className="sr">{names}: </span>{of.moves.map((w, i) => <Chip key={i} who={w} />)}</span><b>{endings[of.ending]}</b></button></li>
  );
}

/** Two buyers, one seat, and the visitor decides who goes when. */
export function Lab() {
  const [mode, setMode] = useState<Mode>("baseline");
  const [moves, setMoves] = useState<readonly Who[]>([]);
  const { applied, playing, play, seek } = usePlayer(moves.length, 1400);
  const all = useMemo(() => run(mode, moves), [mode, moves]);
  const every = useMemo(() => schedules(mode), [mode]);
  const lab = all[applied]!, end = ending(lab), bad = every.filter((s) => s.ending === "two-orders").length;
  const proof = proofs[mode];
  const choose = (m: Mode) => { setMode(m); setMoves([]); seek(0); };
  const act = (who: Who) => { setMoves([...moves.slice(0, applied), who]); seek(applied + 1); };
  const pick = (s: Schedule) => { setMoves(s.moves); play(); };
  return (
    <section className="how" id="lab" aria-labelledby="lab-title">
      <h2 id="lab-title">You decide who goes first</h2>
      <p>Two people attempt the same seat. Press their buttons in any order you like and see whether both end up with an order. Everything can be taken back.</p>
      <div className="line-bar">
        <fieldset className="switch">
          <legend className="sr">Booking code</legend>
          {(["baseline", "protected"] as const).map((m) => <label key={m}><input type="radio" name="lab" checked={mode === m} onChange={() => choose(m)} /><span>{m === "baseline" ? "Without protection" : "With protection"}</span></label>)}
        </fieldset>
        <p className="how-made">Browser model</p>
      </div>
      <div className="lab">
        <Person lab={lab} who="mara" onMove={() => act("mara")} />
        <Seat lab={lab} />
        <Person lab={lab} who="jonah" onMove={() => act("jonah")} />
      </div>
      <div className={`lab-said ${end === "two-orders" ? "is-bad" : end === "one-order" ? "is-good" : ""}`}>
        <p role="status"><b>{applied === 0 ? "Start" : `Step ${applied}`}{end === "two-orders" ? ", one seat and two orders" : end === "one-order" ? ", one seat and one order" : ""}</b> {explain(lab)}</p>
        <div className="tools">
          <Tool icon="reset" label="Start again" onClick={() => { setMoves([]); seek(0); }} disabled={moves.length === 0} />
          <Tool icon="back" label="Take a step back" onClick={() => seek(applied - 1)} disabled={applied === 0} />
          <Tool icon="forward" label="Step forward again" onClick={() => seek(applied + 1)} disabled={applied === moves.length} />
        </div>
      </div>
      <details className="lab-all" key={mode} open={mode === "baseline"}>
        <summary>{bad ? `All ${every.length} possible orders of events. ${bad} of them sell the seat twice` : `All ${every.length} possible orders of events. Every one ends with one order`}</summary>
        <ul>{every.map((s) => <Orders key={s.moves.join()} of={s} moves={moves.join()} onPick={() => pick(s)} />)}</ul>
        <p className="legend">Each letter is one step by Mara (A) or Jonah (B). Choose a row to watch it. {playing ? "Playing now." : ""}</p>
      </details>
      <p className="legend lab-proof">This is a model that runs in your browser, to show the idea. It measures nothing and asks no database. The same question put to a real PostgreSQL: <a href={`${base}/${proof.copy}`}>{proof.test}</a> in <code>{proof.file}:{proof.line}</code>, and <a href={`${base}/recordings/duel-${mode}/trace.json`}>a recorded race (JSON)</a>, the one played at the top of this page.</p>
    </section>
  );
}
