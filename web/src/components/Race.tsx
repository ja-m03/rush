"use client";
import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { raceLive } from "@/lib/live";
import { useLocal } from "@/lib/local";
import { follow, note, say, useArrivals, useJumps, usePlaces, useTour } from "@/lib/place";
import { frames } from "@/lib/playback";
import { account, at } from "@/lib/recording";
import { type Buyer, parseRun, type Run, type Strategy } from "@/lib/trace";
import { usePlayer } from "@/lib/player";
import { announce, day, ms, raceLength, stamp, story } from "@/lib/words";
import { Evidence, type Links } from "./Evidence";
import { Lane } from "./Lane";
import { Masthead } from "./Masthead";
import { Origin } from "./Origin";
import { Said } from "./Said";
import { decided, Notice, scenes, Tour, TourStart } from "./Tour";
import { Transport } from "./Transport";
import { Venue } from "./Venue";
import { Verdict } from "./Verdict";

const SEAT = "C-07";
// Shown only until a recording arrives. They match the frozen duel inputs.
const PLANNED: readonly Buyer[] = [{ buyerId: "buyer-a", alias: "A", name: "Mara" }, { buyerId: "buyer-b", alias: "B", name: "Jonah" }];
const nameOf = (s: Strategy) => `duel-${s}`;
const recorded = (s: Strategy): Links => ({ trace: at(nameOf(s), "trace.json"), report: at(nameOf(s), "report.json") });
const fetchRecording = async (s: Strategy): Promise<Run> => { const { trace, report } = await account(nameOf(s)); return parseRun(trace, report); };

type Slot = { run?: Run; error?: string; busy?: boolean };

type Which = Strategy | "live";

export function Race({ children }: { children: ReactNode }) {
  const local = useLocal(), tour = useTour();
  const [strategy, setStrategy] = useState<Strategy>("baseline");
  const [replaying, setReplaying] = useState(false); // the protected recording, although a live race is possible
  const [slots, setSlots] = useState<Record<Which, Slot>>({ baseline: {}, protected: {}, live: {} });
  const [inspecting, setInspecting] = useState(false);

  // The unsafe path never runs inside the service, so it is always a recording.
  const live = local && strategy === "protected" && !replaying;
  const which: Which = live ? "live" : strategy, slot = slots[which], run = slot.run;
  const all = useMemo(() => (run ? frames(run.trace) : undefined), [run]);
  const total = run?.trace.steps.length ?? 0;
  const { applied, playing, play, seek, pause, pace, setPace } = usePlayer(total);
  const frame = all?.[applied];
  const put = useCallback((s: Which, next: Slot) => setSlots((old) => ({ ...old, [s]: next })), []);

  useEffect(() => {
    if (live || slot.run || slot.error || slot.busy) return;
    put(strategy, { busy: true });
    fetchRecording(strategy).then((r) => put(strategy, { run: r }), (e: Error) => put(strategy, { error: e.message }));
  }, [live, slot, strategy, put]);

  // The address of the page follows what is shown here, and the other way round.
  usePlaces();
  useJumps();
  const wanted = useRef(0);
  useArrivals("duel", ({ card, place, play: start }) => {
    setStrategy(card.name === "duel-baseline" ? "baseline" : "protected");
    setReplaying(true);
    if (start) play(0, start === true ? Infinity : start); else { wanted.current = place.step ?? 0; seek(wanted.current); }
    // A link to the second stop without a step means the moment that stop is about.
    if (!start && place.tour === 2 && place.step === undefined) void decided(card.name).then((n) => { if (n) seek(n); });
  });
  const touch = () => { follow(live ? undefined : nameOf(strategy)); if (!live) note(nameOf(strategy), { step: applied }); };
  useEffect(() => {
    if (live || !run) return;
    if (wanted.current > run.trace.steps.length) say(`The link asks for a later step than this recording has. This is its last one, step ${run.trace.steps.length}.`);
    wanted.current = 0;
    note(nameOf(strategy), { step: applied });
  }, [live, run, strategy, applied]);

  const choose = (next: Strategy) => {
    setStrategy(next); setReplaying(!!tour); seek(0);
    follow(local && !tour && next === "protected" ? undefined : nameOf(next));
  };
  const race = async () => {
    setReplaying(false); follow(undefined); seek(0);
    put("live", { busy: true });
    try {
      put("live", { run: await raceLive() });
      play();
    } catch (e) { put("live", { error: (e as Error).message }); }
  };
  const compare = () => {
    const next = strategy === "baseline" ? "protected" : "baseline";
    choose(next);
    if (local && !tour && next === "protected") void race(); else play();
  };

  const finished = frame?.finished ?? false;
  const words = run && frame ? story(run.trace, frame)
    : live ? { headline: "Same seat. Same buyers.", support: "Press the button and two real HTTP clients race for C-07 through the booking service on this machine." }
    : { headline: "One seat. Two buyers.", support: `Mara and Jonah both want ${SEAT}. This booking code checks the seat, then books it, and never checks again.` };

  const action = live
    ? { label: slot.busy ? "Racing…" : run ? "Race again, live" : "Race for C-07, live", go: race }
    : finished && strategy === "protected" && replaying && local && !tour
      ? { label: "Race for C-07, live", go: race }
    : finished
      ? { label: strategy === "baseline" ? "Run with protection" : "Compare without protection", go: compare }
      : { label: "Watch the race", go: () => { touch(); play(); } };
  const disabled = live ? !!slot.busy : !run;
  const links: Links = live && run ? { trace: `/v1/runs/${run.trace.runId}/report`, report: "" } : recorded(strategy);

  return (
    <>
      <Masthead live={live} mode={live ? "Local live" : run ? run.trace.source === "fixture" ? "Illustrative fixture" : `Recorded run, ${day(run.trace.recordedAt)}` : "Recorded run"} />

      <main id="content" tabIndex={-1} data-tour={tour && scenes[tour - 1]}>
      <Notice />
      <Tour />
      <div className="race">
      <div className="floor">
        <section className="story" aria-label="The race">
          <fieldset className="switch">
            <legend className="sr">Booking strategy</legend>
            {(["baseline", "protected"] as const).map((s) => (
              <label key={s}><input type="radio" name="strategy" checked={strategy === s} onChange={() => choose(s)} /><span>{s === "baseline" ? "Without protection" : "With protection"}</span></label>
            ))}
          </fieldset>
          <h2 className="headline">{words.headline}</h2>
          <div className="lead">
            <p>{slot.error ? <span role="alert" className="problem">{slot.error}</span> : <Said>{words.support}</Said>}</p>
            <button type="button" className="primary" onClick={action.go} disabled={disabled}>{action.label}</button>
            {!tour && <TourStart />}
          </div>
        </section>

        <div className="map"><Venue seatId={SEAT} buyers={run?.trace.buyers ?? PLANNED} frame={frame} />
          <p className="legend">{SEAT} is the only seat on sale in this run. The rest of the room is there for scale.</p></div>

        <div className="lanes">
          {(run?.trace.buyers ?? PLANNED).map((b) => (
            <Lane key={b.buyerId} buyer={b} view={frame?.buyers[b.buyerId]} look={frame?.seat ?? "available"} seatId={SEAT} latest={applied} />
          ))}
          <Verdict run={run} frame={frame} onEvidence={() => setInspecting(true)} />
        </div>

        <Transport total={total} applied={applied} playing={playing} clock={stamp(run?.trace.steps[applied - 1]?.atUs ?? 0)}
          said={run ? announce(run.trace, run.trace.steps[applied - 1]) : ""} note={run ? `Slow motion, one step at a time. The race for the seat took ${ms(raceLength(run.trace))}.` : ""}
          pace={pace} onPace={setPace} onSeek={(n) => { touch(); seek(n); }} onPlay={() => { touch(); play(applied >= total ? 0 : applied); }} onPause={pause} />
      </div>
      {!live && run && <Origin name={nameOf(strategy)} speed={`Workload ${run.trace.manifest.id}: two buyers, one seat. Shown step by step, not in real time.`} onTouch={touch} />}
      </div>
      <p className="sr" role="status">{run ? `${announce(run.trace, run.trace.steps[applied - 1])} ${finished ? words.headline : ""}` : ""}</p>

      {children}
      </main>
      {inspecting && run && <Evidence run={run} live={live} links={links} onClose={() => setInspecting(false)} />}
    </>
  );
}
