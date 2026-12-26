"use client";
import { type PointerEvent, useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { Change } from "@/lib/evidence";
import { parseHistory } from "@/lib/evidence";
import { findTrace, operations, seatHistory } from "@/lib/live";
import { useLocal } from "@/lib/local";
import { useNear } from "@/lib/near";
import { begin, curve, doing, height, isLate, merge, parseTrace, parseView, type Payment, picture, plural, type Row, rows, type Sample, span, standing, type Trace, type View, worth } from "@/lib/operations";
import { show } from "@/lib/place";
import type { Seat } from "@/lib/stream";
import { day, time } from "@/lib/words";
import { Inspector, type Source } from "./Inspector";

const url = `${process.env.NEXT_PUBLIC_BASE_PATH ?? ""}/recordings/operations.json`;
const POLL_MS = 2000;
const nobody = new Map<string, string>();
const word: Record<Payment["state"], string> = { open: "not finished", done: "finished", unresolved: "given up" };

/** A recorded look at the service, with the traces of what stood out. */
interface Recorded { recordedAt: string; revision: string; happened: string; view: View; traces: Record<string, Trace>; seats: Record<string, unknown> }
function parseRecorded(raw: any): Recorded {
  if (raw?.kind !== "rush.operations" || raw.source !== "measured") throw new Error("This recording of the service is not a measured one.");
  return { ...raw, view: parseView(raw.view), traces: Object.fromEntries(Object.entries(raw.traces).map(([k, t]) => [k, parseTrace(t)])) };
}

/** What a change leaves behind. After any other the seat is free again. */
const after: Record<string, Seat["state"]> = { "seat.held": "HELD", "checkout.started": "PAYMENT_PENDING", "seat.confirmed": "CONFIRMED" };
const LINES = [[10, "10 ms"], [100, "100 ms"], [1000, "1 s"], [10_000, "10 s"], [100_000, "100 s"]] as const;

/** Every payment step as one dot: when it began and how long it took. */
function Chart({ view, chosen, onPick }: { view: View; chosen?: string; onPick: (p: Payment) => void }) {
  const box = useRef<HTMLDivElement>(null), [over, setOver] = useState<Payment>();
  const end = Date.parse(view.at), from = begin(view), ago = Math.round((end - from) / 60_000);
  const dots = useMemo(() => (view.payments ?? []).map((p) => ({ p, x: (Date.parse(p.startedAt) - from) / (end - from), y: height(p.tookMs) })).filter((d) => d.x >= 0 && d.x <= 1), [view, from, end]);
  // A few names, and only where nothing stands in their way.
  const named = new Map<string, number>();
  for (const { trace, operation } of worth(view, 250)) {
    const d = dots.find((q) => q.p.operation === operation);
    const side = d && d.x > 0.85 ? -1 : 1, clear = d && dots.every(({ p, x }) => p.operation === operation || p.tookMs < 1000 || (x - d.x) * side < 0 || (x - d.x) * side > 0.07);
    if (d && clear && trace && named.size < 3 && [...named.values()].every((x) => Math.abs(x - d.x) > 0.2)) named.set(operation, d.x);
  }
  const near = (e: PointerEvent) => {
    const r = box.current!.getBoundingClientRect();
    let best: Payment | undefined, d = 24;
    for (const { p, x, y } of dots) { const far = Math.hypot(x * r.width - (e.clientX - r.left), (1 - y) * r.height - (e.clientY - r.top)); if (far < d) { d = far; best = p; } }
    return best;
  };
  return (
    <figure className="pay-chart">
      <figcaption><b>Every payment step{ago < 10 ? "" : " of the last ten minutes"}</b><span className="legend">Higher is slower. Ten times slower with each line.</span></figcaption>
      <div className="pay-plot" aria-hidden="true">
        <div ref={box} onPointerMove={(e) => setOver(near(e))} onPointerLeave={() => setOver(undefined)} onClick={(e) => { const p = near(e as unknown as PointerEvent); if (p) onPick(p); }} style={{ cursor: over ? "pointer" : "default" }}>
          {LINES.map(([ms, name]) => <i key={ms} className="pay-line" style={{ bottom: `${height(ms) * 100}%` }}><span>{name}</span></i>)}
          <i className="pay-line is-limit" style={{ bottom: `${height(view.lateMs) * 100}%` }}><span>over {span(view.lateMs).replace(".0", "")}</span></i>
          {dots.map(({ p, x, y }) => {
            const late = isLate(p, view.lateMs), label = named.has(p.operation);
            return <b key={p.operation} data-trace={p.trace} className={`pay-dot ${p.state === "unresolved" ? "is-stuck" : p.state === "open" ? "is-open" : late ? "is-late" : ""} ${p.trace && p.trace === chosen ? "is-chosen" : ""}`} style={{ left: `${x * 100}%`, bottom: `${y * 100}%` }}>{label && <span className={x > 0.85 ? "is-left" : ""}>{p.seatId}</span>}</b>;
          })}
        </div>
        <p><span>{ago < 2 ? `${Math.round((end - from) / 1000)} seconds` : `${ago} minutes`} ago</span><span>now</span></p>
      </div>
      <ul className="pay-key" aria-hidden="true"><li><b className="pay-dot" />in time</li><li><b className="pay-dot is-late" />late</li><li><b className="pay-dot is-open" />not finished</li><li><b className="pay-dot is-stuck" />given up</li></ul>
      <p className="legend pay-over">{over ? `${over.seatId}: ${doing(over.kind).toLowerCase()}, ${span(over.tookMs)}, ${plural(over.attempts, "try", "tries")}, ${word[over.state]}. Click for its trace.`
        : view.payments === null ? "Unknown. The database did not answer." : dots.length ? `${plural(dots.length, "step")} shown${view.paymentsTotal > (view.payments?.length ?? 0) ? `, the slowest of ${view.paymentsTotal.toLocaleString("en")}` : ""}. Each payment has two: approve, then collect.` : "No payments in the last ten minutes. Start a race or a crowd above, and they appear here."}</p>
    </figure>
  );
}

function Line({ row, samples, from, to, at }: { row: Row; samples: readonly Sample[]; from: number; to: number; at: number }) {
  const { parts } = useMemo(() => curve(samples, row.of, from, to), [samples, row, from, to]);
  return (
    <span className="ops-curve" aria-hidden="true">
      <svg viewBox="0 0 100 24" preserveAspectRatio="none">{parts.map((p, i) => (p.length === 1 ? <path key={i} d={`M${p[0]![0] * 100} ${23 - p[0]![1] * 22}h.4`} /> : <polyline key={i} points={p.map(([x, y]) => `${(x * 100).toFixed(2)},${(23 - y * 22).toFixed(2)}`).join(" ")} />))}</svg>
      <i style={{ left: `${((at - from) / (to - from)) * 100}%` }} />
    </span>
  );
}

/** Eight readings, each with what it means. One moment is read out for all of them. */
function Board({ view, live }: { view: View; live: boolean }) {
  // A recording opens where most was going on, because its end is quiet.
  const [back, setBack] = useState(() => (live ? 0 : view.samples.length - 1 - view.samples.reduce((best, s, n, all) => (s.requests > all[best]!.requests ? n : best), 0))); // samples before the newest one
  const { samples } = view, i = Math.max(0, samples.length - 1 - back), s = samples[i];
  const to = Date.parse(view.at), from = begin(view);
  if (!s) return <p className="legend">The first numbers come two seconds after the service has started.</p>;
  const move = (e: PointerEvent<HTMLElement>) => {
    const r = e.currentTarget.getBoundingClientRect(), t = from + ((e.clientX - r.left) / r.width) * (to - from);
    let best = 0; samples.forEach((x, n) => { if (Math.abs(Date.parse(x.at) - t) < Math.abs(Date.parse(samples[best]!.at) - t)) best = n; });
    setBack(samples.length - 1 - best);
  };
  return (
    <div className="ops">
      <div className="ops-when">
        <label>Moment <input type="range" min={0} max={samples.length - 1} value={i} onChange={(e) => setBack(samples.length - 1 - Number(e.target.value))} aria-valuetext={back ? time(s.at) : "newest"} /></label>
        <span>{time(s.at)}{back ? "" : ", newest"}</span>
        <button type="button" className="quiet" onClick={() => setBack(0)} disabled={!back}>Newest</button>
      </div>
      <dl>{rows.map((r) => (
        <div key={r.id} className={r.warn(s) ? "is-warn" : ""}>
          <dt>{r.name}<small>{r.means}</small></dt>
          <dd><span className="ops-hit" onPointerMove={move} onPointerDown={move}><Line row={r} samples={samples} from={from} to={to} at={Date.parse(s.at)} /></span><b>{r.say(s)}</b></dd>
        </div>))}</dl>
    </div>
  );
}

function Traced({ of, asked, source, onClose }: { of: Trace; asked: number; source: Source; onClose: () => void }) {
  const p = useMemo(() => picture(of), [of]), [seat, setSeat] = useState<Seat>(), [start, setStart] = useState(0), [problem, setProblem] = useState(""), head = useRef<HTMLHeadingElement>(null);
  // Whoever asks for a trace is taken to it, also when it was open already.
  useEffect(() => { head.current?.focus({ preventScroll: true }); head.current?.scrollIntoView({ block: "nearest" }); }, [of.trace, asked]);
  const open = () => source.load(of.seatId).then(({ changes }) => {
    const last = changes.at(-1) as Change | undefined;
    if (!last) throw new Error("This seat has no history.");
    const state = after[last.kind] ?? "AVAILABLE";
    setStart(changes[0]!.at); setSeat({ seatId: of.seatId, state, version: last.version, ...(state === "AVAILABLE" ? {} : { holdId: last.holdId, buyer: last.buyer }) }); setProblem("");
  }).catch((e: Error) => setProblem(e.message));
  const pct = (ms: number) => `${Math.min(100, Math.max(0, (ms / p.endMs) * 100))}%`;
  return (
    <div className="traced">
      <article aria-labelledby="traced-title">
        <header><h3 id="traced-title" ref={head} tabIndex={-1}>Where the time went, seat <span>{of.seatId}</span></h3><button type="button" className="quiet" onClick={onClose}>Close</button></header>
        <p>{p.why}</p>
        <ol className="bars">{p.bars.map((b) => (
          <li key={b.key} className={`is-${b.tone}`}>
            <span>{b.name}{b.note && <small>{b.note}</small>}</span>
            <span className="bar" aria-hidden="true"><i style={{ left: pct(b.from), width: `max(3px, ${pct((b.to ?? p.endMs) - b.from)})` }} /></span>
            <code>{span((b.to ?? p.endMs) - b.from)}</code>
          </li>))}</ol>
        {p.marks.length > 0 && <p className="legend">{p.marks.map((m) => `${m.name} after ${span(Math.max(0, m.at))}`).join(". ")}.</p>}
        <p className="traced-do"><button type="button" className="primary" onClick={open}>Open seat {of.seatId}</button></p>
        {problem && <p role="alert" className="problem">{problem}</p>}
        <dl><div><dt>Trace</dt><dd><code>{of.trace}</code> <span className="legend">the number of the buyer’s request. The logs of the API, the worker and the provider have it too.</span></dd></div>
          <div><dt>Run</dt><dd><code>{of.runId}</code></dd></div><div><dt>Payment</dt><dd><code>{of.checkoutId}</code></dd></div></dl>
      </article>
      {seat && <Inspector seatId={seat.seatId} seat={seat} source={source} until={Infinity} start={start} names={nobody} onSelect={(id) => { if (!id) setSeat(undefined); }} />}
    </div>
  );
}

export function Operations() {
  const local = useLocal(), section = useRef<HTMLElement>(null), [near, come] = useNear(section), [picks, setPicks] = useState(0);
  const [view, setView] = useState<View>(), [recorded, setRecorded] = useState<Recorded>(), [lost, setLost] = useState(""), [now, setNow] = useState(0), [all, setAll] = useState(false);
  const [trace, setTrace] = useState<Trace>(), [problem, setProblem] = useState(""), newest = useRef<View>(undefined), asked = useRef("");

  // The service is asked only while somebody can see the answer.
  useEffect(() => {
    if (!near || !local) return;
    let over = false, timer: ReturnType<typeof setTimeout>;
    const ask = async () => {
      if (!document.hidden || !newest.current) {
        try {
          const news = await operations(newest.current?.samples.at(-1)?.seq ?? 0);
          if (over) return;
          // A restarted service counts anew, so what was left out has to be fetched.
          const changed = newest.current && newest.current.service !== news.service;
          newest.current = changed ? await operations(0) : merge(newest.current, news);
          if (over) return;
          setView(newest.current); setLost("");
        } catch (e) { if (!over) setLost((e as Error).message); }
        setNow(Date.now());
      }
      if (!over) timer = setTimeout(ask, POLL_MS);
    };
    void ask();
    return () => { over = true; clearTimeout(timer); };
  }, [near, local]);
  useEffect(() => {
    if (!near || local || recorded) return;
    let over = false;
    fetch(url).then(async (r) => { if (!r.ok) throw new Error("The recording of the service is missing from this copy of the site."); const got = parseRecorded(await r.json()); if (!over) { setRecorded(got); setView(got.view); } }).catch((e: Error) => { if (!over) setLost(e.message); });
    return () => { over = true; };
  }, [near, local, recorded]);

  const pick = useCallback(async (id: string) => {
    if (!id) { setProblem("This payment was not started by a request, so it has no trace."); return; }
    asked.current = id; setProblem("");
    try {
      const found = local ? await findTrace(id) : recorded?.traces[id];
      if (!found) throw new Error("This recording has the traces of the late payments only.");
      if (asked.current === id) setTrace(found);
    } catch (e) { if (asked.current === id) { setTrace(undefined); setProblem((e as Error).message); } }
  }, [local, recorded]);
  // An open payment goes on, so its trace is read again until it is over.
  const unfinished = local && trace?.steps.some((s) => s.what === "operation" && !s.endedAt);
  useEffect(() => { if (!unfinished || !trace) return; const t = setTimeout(() => void pick(trace.trace), 1500); return () => clearTimeout(t); }, [unfinished, trace, pick]);
  // A dashboard may lead here: #watch, or #trace=req_… for one payment.
  useEffect(() => {
    const read = () => {
      const id = /^#trace=(req_[a-z0-9]{16})$/.exec(location.hash)?.[1];
      if (location.hash === "#watch" || (id && local)) come();
      if (id && local) show("watch");
      if (id && local) void pick(id);
    };
    read();
    window.addEventListener("hashchange", read);
    return () => window.removeEventListener("hashchange", read);
  }, [local, come, pick]);

  const source = useMemo<Source | undefined>(() => trace && ({ key: trace.runId, live: false, load: async (seat) => {
    if (local) return seatHistory(trace.runId, seat);
    const raw = recorded?.seats[`${trace.runId}/${seat}`];
    if (!raw) throw new Error("This recording does not have that seat.");
    return { ...parseHistory(raw, seat), raw };
  } }), [trace, local, recorded]);

  const clock = local ? now : view ? Date.parse(view.at) : 0, late = view ? worth(view, 250) : [], first = all ? late : late.slice(0, 6);
  const how = view && standing(view, lost ? Infinity : clock);
  return (
    <section className="how" id="watch" ref={section} aria-labelledby="watch-title">
      <h2 id="watch-title">Watch it run</h2>
      <p>{local ? "What the services on this computer are doing, from their own records. Find a payment that took too long, see where the time went, and open its seat."
        : recorded ? `Recorded ${day(recorded.recordedAt)} at ${time(recorded.recordedAt)}, source ${recorded.revision}. ${recorded.happened}` : "How the services were doing in a recorded moment."}</p>
      {how && <p className={`ops-standing is-${how.tone}`} role="status"><b>{how.text}</b>{how.tone === "unknown" && <span>{view!.readAt ? ` Last known at ${time(view!.readAt)}. What is drawn below is older than it looks.` : ""}</span>}</p>}
      {lost && <p role="alert" className="problem">{lost}{view && local ? ` The last answer came at ${time(view.at)}.` : ""}</p>}
      {!view && !lost && <p className="legend ops-room">{local ? "Asking…" : "Loading…"}</p>}
      {view && (
        <>
          <Chart view={view} chosen={trace?.trace} onPick={(p) => { setPicks((n) => n + 1); void pick(p.trace); }} />
          {first.length > 0 && (
            <>
            <div className="scroll pay-late" role="region" aria-label="Payments worth a look" tabIndex={0}>
              <table>
                <thead><tr><th scope="col">Seat</th><th scope="col">Step</th><th scope="col">Took</th><th scope="col">Tries</th><th scope="col">State</th><th scope="col"><span className="sr">Trace</span></th></tr></thead>
                <tbody>{first.map((p) => (
                  <tr key={p.operation} className={p.trace === trace?.trace ? "is-chosen" : ""}><td><code>{p.seatId}</code></td><td>{doing(p.kind)}</td><td><code>{span(p.tookMs)}</code></td><td>{p.attempts}</td><td>{word[p.state]}</td>
                    <td><button type="button" className="quiet" onClick={() => { setPicks((n) => n + 1); void pick(p.trace); }} aria-label={`Show trace of ${p.seatId}, ${doing(p.kind).toLowerCase()}`}>Show trace</button></td></tr>))}</tbody>
              </table>
            </div>
            {late.length > 6 && <p className="pay-more"><button type="button" className="quiet" aria-expanded={all} onClick={() => setAll(!all)}>{all ? "Show only the first 6" : `Show all ${late.length}`}</button></p>}
            </>)}
          {problem && <p role="alert" className="problem">{problem}</p>}
          {trace && source && <Traced asked={picks} key={trace.trace} of={trace} source={source} onClose={() => { asked.current = ""; setTrace(undefined); }} />}
          <h3 className="ops-title">The rest of the machine</h3>
          <Board view={view} live={!!local} />
        </>)}
    </section>
  );
}
