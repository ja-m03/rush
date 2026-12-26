"use client";
import { useState } from "react";
import { find, lookOf, lookWord, type Names, who } from "@/lib/evidence";
import type { Seat, View } from "@/lib/stream";
import { rows } from "@/lib/stream";

const MOST = 40; // one row of the room

/** The room without the picture: a count for each row, and every seat by name. */
export function SeatList({ view, twice, names, selected, row, onSelect, onRow }: { view: View; twice?: ReadonlySet<string>; names: Names; selected?: string; row?: string; onSelect: (id: string) => void; onRow: (row?: string) => void }) {
  const [query, setQuery] = useState("");
  const found = find(query, view, names), all = rows(view), inRow = query ? found.rows[0] : row;
  const seats: Seat[] | undefined = inRow ? (all.find(([r]) => r === inRow)?.[1] ?? []) : query.trim() ? found.seats.map((id) => view.seats.get(id)).filter((s) => !!s) : undefined;
  return (
    <details className="room-list">
      <summary>Find a seat in a list</summary>
      <div className="room-find">
        <label htmlFor="seat-query">Seat, row or buyer</label>
        <input id="seat-query" type="search" autoComplete="off" placeholder="C-07, row D, 019" value={query} onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => { if (e.key === "Enter" && seats?.length === 1) onSelect(seats[0]!.seatId); }} />
        {(query || row) && <button type="button" className="quiet" onClick={() => { setQuery(""); onRow(undefined); }}>All rows</button>}
      </div>
      <p className="legend" role="status">{!seats ? `${all.length} ${all.length === 1 ? "row is" : "rows are"} on sale.`
        : seats.length === 0 ? "Nothing on sale here matches. Seats look like C-07, buyers like 019."
        : seats.length > MOST ? `${seats.length} seats match. The first ${MOST} are shown.` : `${seats.length} ${seats.length === 1 ? "seat" : "seats"}.`}</p>
      {(!seats || seats.length > 0) && <div className="scroll room-table" tabIndex={0} role="group" aria-label="Seats">
        {seats
          ? <table><thead><tr><th scope="col">Seat</th><th scope="col">State</th><th scope="col">Buyer</th><th scope="col">Changes so far</th></tr></thead>
              <tbody>{seats.slice(0, MOST).map((s) => { const look = lookOf(s, twice?.has(s.seatId)); return (
                <tr key={s.seatId} className={s.seatId === selected ? "is-chosen" : ""}><th scope="row"><button type="button" aria-pressed={s.seatId === selected} onClick={() => onSelect(s.seatId)}>{s.seatId}</button></th>
                  <td><i className={`seat-cell is-${look}`} aria-hidden="true" />{lookWord[look]}</td><td>{s.buyer ? who(s.buyer, names) : ""}</td><td>{s.version}</td></tr>); })}</tbody></table>
          : <table><thead><tr><th scope="col">Row</th><th scope="col">Free</th><th scope="col">Held</th><th scope="col">Paying</th><th scope="col">Sold</th></tr></thead>
              <tbody>{all.map(([r, list]) => { const n = (state: string) => list.filter((s) => s.state === state).length; return (
                <tr key={r}><th scope="row"><button type="button" onClick={() => onRow(r)}>Row {r}</button></th><td>{n("AVAILABLE")}</td><td>{n("HELD")}</td><td>{n("PAYMENT_PENDING")}</td><td>{n("CONFIRMED")}</td></tr>); })}</tbody></table>}
      </div>}
    </details>
  );
}
