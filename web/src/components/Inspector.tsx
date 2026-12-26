"use client";
import { useEffect, useMemo, useState } from "react";
import { type Change, entries, type Entry, type Evidence, groupBy, lookOf, lookWord, type Names, refusals, unsettled, who } from "@/lib/evidence";
import type { Seat } from "@/lib/stream";
import { seatSpot } from "@/lib/venue";
import { HERO } from "./Room";

/** Where the story of a seat comes from. */
export interface Source { key: string; live: boolean; load: (seatId: string) => Promise<{ changes: Change[]; evidence: Evidence; raw: unknown; truncated?: boolean }> }
type Loaded = Awaited<ReturnType<Source["load"]>> & { of: string };

const codeWords: Record<string, string> = {
  SEAT_UNAVAILABLE: "told that it is taken", ADMISSION_REQUIRED: "not their turn yet", ADMISSION_EXPIRED: "their turn was over", BUYER_HAS_ACTIVE_HOLD: "had a seat already", BUYER_ALREADY_BOOKED: "had bought already",
  SOLD_OUT: "everything was sold", HOLD_EXPIRED: "came back too late", HOLD_ALREADY_CANCELLED: "had given it back", PAYMENT_DECLINED: "their payment was declined", BOOKING_CONFIRMED: "it was theirs already",
};

export function Inspector({ seatId, seat, twice, source, until, start, names, onSelect, onTime }: {
  seatId?: string; seat?: Seat; twice?: boolean; source?: Source; until: number; start: number; names: Names; onSelect: (id?: string) => void; onTime?: (e: Entry) => void;
}) {
  const [loaded, setLoaded] = useState<Loaded>(), [problem, setProblem] = useState(""), [again, setAgain] = useState(0);
  const of = source && seatId ? `${source.key} ${seatId}` : "", onSale = !!seat;
  // A live seat is asked about again when it changes. A recorded one never changes.
  const version = source?.live ? seat?.version : 0;
  useEffect(() => { setAgain(0); setProblem(""); }, [of]);
  useEffect(() => {
    if (!source || !seatId || !onSale) return;
    let over = false, later: ReturnType<typeof setTimeout> | undefined;
    source.load(seatId).then((l) => {
      if (over) return;
      setProblem(""); setLoaded({ ...l, of });
      // Collecting the money changes nothing about the seat, so nobody announces it.
      if (source.live && unsettled(l.evidence) && again < 20) later = setTimeout(() => setAgain((n) => n + 1), 500);
    }, (e: Error) => { if (!over) setProblem(e.message); });
    return () => { over = true; clearTimeout(later); };
  }, [source, seatId, onSale, version, of, again]);

  const own = loaded?.of === of ? loaded : undefined;
  const changes = useMemo(() => own?.changes ?? [], [own]);
  const clock = (at: number) => `${((at - start) / 1000).toFixed(2)} s`;

  if (!seatId) return (
    <aside className="inspector is-empty" aria-label="Seat inspector">
      <h3>Pick a seat</h3>
      <p>Every seat keeps its whole story: who asked for it, who got it and until when, and what happened to the money.</p>
      <p><button type="button" className="quiet" onClick={() => onSelect(HERO)}>Start with {HERO}</button></p>
      <p className="legend">Click the map, use the arrow keys on it, or look a seat up in the list below.</p>
    </aside>);

  const spot = seatSpot(seatId), look = lookOf(seat, twice);
  const list = entries(changes, own?.evidence, until, names, clock), more = changes.filter((c) => c.at > until).length;
  const refused = own ? refusals(own.evidence, until) : [], why = groupBy(refused, (a) => a.code ?? "");
  const receipts = own?.evidence.receipts.filter((r) => Date.parse(r.issuedAt) <= until) ?? [];
  return (
    <aside className="inspector" aria-label={`Seat ${seatId}`}>
      <header>
        <h3>{seatId}</h3>
        <p className={`inspector-state is-${look}`}><i className={`seat-cell is-${look}`} aria-hidden="true" />{lookWord[look]}{seat?.buyer && look !== "disputed" && <span> {look === "sold" ? "to" : "by"} {who(seat.buyer, names)}</span>}</p>
        <button type="button" className="quiet" onClick={() => onSelect(undefined)}>Close</button>
      </header>
      <p className="legend">Row {spot.row}, seat {spot.number}, block {spot.block} of 4</p>
      {problem && <p role="alert" className="problem">{problem}</p>}
      {!onSale ? <p>{source ? "This seat was not on sale in this run. It is here to complete the room." : "There is nothing to tell until the seats are known."}</p>
        : !own ? null
        : list.length === 0 ? <p>Nobody has had this seat {more ? "yet" : "in this run"}.{refused.length > 0 && ` ${refused.length} asked without success.`}</p>
        : <ol className="inspector-story">{list.map((e) => (
            <li key={e.key} className={`is-${e.tone}`}>
              {onTime ? <button type="button" className="inspector-time" onClick={() => onTime(e)} aria-label={`Go to ${clock(e.at)}`}>{clock(e.at)}</button> : <time>{clock(e.at)}</time>}
              <div><b>{e.text}</b>{e.detail && <small>{e.detail}</small>}
                <details><summary>{e.version ? `Version ${e.version - 1} became ${e.version}` : "No change to the seat"}</summary>
                  <dl>{e.codes.map(([k, v]) => <div key={k}><dt>{k}</dt><dd><code>{v}</code></dd></div>)}</dl></details></div>
            </li>))}</ol>}
      {more > 0 && <p className="legend">{more} more {more === 1 ? "change comes" : "changes come"} after this moment.</p>}
      {receipts.length > 1 && <p className="problem"><b>{receipts.length} order numbers for one seat:</b> {receipts.map((r) => `${r.orderId} for ${who(r.buyerId.replace(/^buyer-/, ""), names)}`).join(", ")}.</p>}
      {refused.length > 0 && <details className="inspector-refused"><summary>{refused.length} {refused.length === 1 ? "request was" : "requests were"} turned down</summary>
        <ul>{[...why].map(([code, all]) => <li key={code}><b>{all.length}</b> {codeWords[code] ?? code}: {all.slice(0, 5).map((a) => who(a.buyerId.replace(/^buyer-/, ""), names)).join(", ")}{all.length > 5 && ` and ${all.length - 5} more`}</li>)}</ul></details>}
      {own ? <details className="inspector-raw"><summary>What is stored, as JSON</summary><pre tabIndex={0}>{JSON.stringify(own.raw, null, 1)}</pre></details>
        : onSale && !problem && <p className="legend">Reading the evidence…</p>}
      {own?.truncated && <p className="legend">Only the first 200 of each are shown.</p>}
    </aside>
  );
}
