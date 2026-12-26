"use client";
import { type KeyboardEvent, memo, type PointerEvent, type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { type Look, lookOf, lookWord, type Names, standing, who } from "@/lib/evidence";
import type { Seat, View } from "@/lib/stream";
import { allSeats, ROWS, rowArc, rowEnd, seatAt, type SeatSpot, seatSpot, stageFront, step, VENUE } from "@/lib/venue";

const BOX = { x: -16, y: 44, w: 1032, h: 604 }, MID = { x: BOX.x + BOX.w / 2, y: BOX.y + BOX.h / 2 };
const ZOOMS = [1, 2, 4, 8] as const;
export const HERO = "C-07";
const byRow = ROWS.split("").map((row) => ({ row, spots: allSeats.filter((s) => s.row === row), left: rowEnd(row, -1), right: rowEnd(row, 1) }));

/** A seat is one path. Its shape says the state, not only its color. */
function shape({ x, y, r }: SeatSpot, look: Look): string {
  const ring = (q: number) => `M${x - q} ${y}a${q} ${q} 0 1 0 ${2 * q} 0a${q} ${q} 0 1 0 ${-2 * q} 0`, d = r * 0.42;
  switch (look) {
    case "off": return ring(r * 0.3);
    case "held": return `${ring(r)}${ring(r * 0.16)}`;
    case "paying": return `${ring(r)}M${x - r * 0.5} ${y}h${r}`;
    case "disputed": return `${ring(r)}M${x - d} ${y - d}l${2 * d} ${2 * d}m0 ${-2 * d}l${-2 * d} ${2 * d}`;
    default: return ring(r);
  }
}

const Row = memo(function Row({ row, spots, seats, twice, selected, stop, names }: { row: string; spots: SeatSpot[]; seats: (Seat | undefined)[]; twice?: ReadonlySet<string>; selected?: string; stop?: string; names: Names }) {
  return (
    <g role="row" aria-label={`Row ${row}`}>
      {spots.map((s, i) => {
        const seat = seats[i], look = lookOf(seat, twice?.has(s.id));
        return <path key={s.id} role="gridcell" data-seat={s.id} tabIndex={s.id === stop ? 0 : -1} aria-selected={s.id === selected} className={`room-dot is-${look}`} d={shape(s, look)}
          aria-label={`${s.id}, ${lookWord[look].toLowerCase()}${seat?.buyer ? `, ${who(seat.buyer, names)}` : ""}`} />;
      })}
    </g>
  );
}, (a, b) => a.selected === b.selected && a.stop === b.stop && a.names === b.names && a.twice === b.twice && a.seats.every((s, i) => s === b.seats[i]));

export interface RoomProps { view?: View; twice?: ReadonlySet<string>; names: Names; selected?: string; row?: string; onSelect: (seatId?: string) => void; onRow: (row?: string) => void; empty: ReactNode }

/** The whole venue. It draws what it is given and knows nothing about where that comes from. */
export function Room({ view, twice, names, selected, row, onSelect, onRow, empty }: RoomProps) {
  const svg = useRef<SVGSVGElement>(null), drag = useRef<{ x: number; y: number; cx: number; cy: number; moved: boolean }>(undefined);
  const [zoom, setZoom] = useState({ k: 1, x: MID.x, y: MID.y }), [dragging, setDragging] = useState(false);
  const stop = selected ?? HERO, sale = view && standing(view);
  const rows = useMemo(() => byRow.map((r) => ({ ...r, seats: r.spots.map((s) => view?.seats.get(s.id)) })), [view]);

  /** Shows a part of the room, never anything beside it. */
  const look = useCallback((k: number, x: number, y: number) => {
    const w = BOX.w / k / 2, h = BOX.h / k / 2, within = (v: number, from: number, size: number, half: number) => Math.min(Math.max(v, from + half), from + size - half);
    setZoom({ k, x: within(x, BOX.x, BOX.w, w), y: within(y, BOX.y, BOX.h, h) });
  }, []);
  const scale = () => (svg.current?.getBoundingClientRect().width ?? BOX.w) / BOX.w; // screen pixels for one unit
  const goTo = useCallback((id: string) => {
    const s = seatSpot(id);
    look(ZOOMS.find((k) => 2 * s.r * k * scale() >= 28) ?? 8, s.x, s.y); // large enough to touch
  }, [look]);
  const by = (n: 1 | -1) => {
    const k = ZOOMS[Math.min(Math.max(ZOOMS.indexOf(zoom.k as 1) + n, 0), ZOOMS.length - 1)]!, s = selected && zoom.k === 1 ? seatSpot(selected) : zoom;
    look(k, s.x, s.y);
  };
  /** Keeps the seat in sight when the keyboard leads out of the part shown. */
  const follow = useCallback((id: string) => {
    const s = seatSpot(id);
    setZoom((z) => (z.k > 1 && (Math.abs(s.x - z.x) > (BOX.w / z.k) * 0.4 || Math.abs(s.y - z.y) > (BOX.h / z.k) * 0.4) ? { ...z, x: Math.min(Math.max(s.x, BOX.x + BOX.w / z.k / 2), BOX.x + BOX.w - BOX.w / z.k / 2), y: Math.min(Math.max(s.y, BOX.y + BOX.h / z.k / 2), BOX.y + BOX.h - BOX.h / z.k / 2) } : z));
  }, []);
  const chosen = useRef(selected);
  useEffect(() => { if (selected && selected !== chosen.current) follow(selected); chosen.current = selected; }, [selected, follow]);

  const onKeyDown = (e: KeyboardEvent<SVGSVGElement>) => {
    if (e.altKey || e.metaKey) return;
    const next = step(stop, e.key, e.ctrlKey);
    if (next) { onSelect(next); svg.current?.querySelector<SVGElement>(`[data-seat="${next}"]`)?.focus({ preventScroll: true }); }
    else if (e.key === "Enter" || e.key === " ") { onSelect(stop); goTo(stop); }
    else if (e.key === "Escape") { if (zoom.k > 1) look(1, MID.x, MID.y); else onSelect(undefined); }
    else if (e.key === "+" || e.key === "=") by(1);
    else if (e.key === "-") by(-1);
    else return;
    e.preventDefault();
  };

  const under = (e: PointerEvent | React.MouseEvent) => {
    const box = svg.current!.getBoundingClientRect(), s = box.width / BOX.w;
    return { x: ((e.clientX - box.left) / s + BOX.x - MID.x) / zoom.k + zoom.x, y: ((e.clientY - box.top) / s + BOX.y - MID.y) / zoom.k + zoom.y, reach: Math.max(2, 14 / s / zoom.k) };
  };
  const onPointerMove = (e: PointerEvent<SVGSVGElement>) => {
    const d = drag.current;
    if (!d || zoom.k === 1) return;
    const dx = e.clientX - d.x, dy = e.clientY - d.y;
    if (!d.moved && Math.hypot(dx, dy) < 5) return;
    if (!d.moved) { d.moved = true; setDragging(true); svg.current!.setPointerCapture(e.pointerId); }
    const s = scale() * zoom.k;
    look(zoom.k, d.cx - dx / s, d.cy - dy / s);
  };
  const onClick = (e: React.MouseEvent) => {
    const moved = drag.current?.moved;
    drag.current = undefined; setDragging(false);
    if (moved) return;
    const p = under(e), spot = seatAt(p.x, p.y, p.reach);
    if (!spot) return;
    onSelect(spot.id);
    svg.current?.querySelector<SVGElement>(`[data-seat="${spot.id}"]`)?.focus({ preventScroll: true });
  };

  const at = selected ? seatSpot(selected) : undefined;
  return (
    <div className="room">
      <div className="room-bar">
        <p className={`room-sale ${sale ? `is-${sale.state}` : ""}`}><b>{sale?.title ?? VENUE}</b> <span>{sale?.text ?? empty}</span></p>
        <div className="room-tools" role="group" aria-label="Map">
          <button type="button" className="quiet" onClick={() => { onSelect(HERO); goTo(HERO); }}>Find {HERO}</button>
          <label className="room-row"><span>Row</span>
            <select aria-label="Row" value={row ?? ""} onChange={(e) => onRow(e.target.value || undefined)}><option value="">All</option>{byRow.map((r) => <option key={r.row}>{r.row}</option>)}</select></label>
          <button type="button" className="tool" aria-label="Zoom out" onClick={() => by(-1)} disabled={zoom.k === 1}><svg viewBox="0 0 24 24" className="line" aria-hidden="true"><path d="M5 12h14" /></svg></button>
          <button type="button" className="tool" aria-label="Zoom in" onClick={() => by(1)} disabled={zoom.k === 8}><svg viewBox="0 0 24 24" className="line" aria-hidden="true"><path d="M5 12h14M12 5v14" /></svg></button>
          <button type="button" className="quiet" onClick={() => look(1, MID.x, MID.y)} disabled={zoom.k === 1}>Whole room</button>
        </div>
      </div>
      <svg ref={svg} className={`room-map ${zoom.k > 1 ? "is-close" : ""} ${dragging ? "is-dragged" : ""}`} data-zoom={zoom.k} viewBox={`${BOX.x} ${BOX.y} ${BOX.w} ${BOX.h}`} role="grid" aria-rowcount={ROWS.length} aria-colcount={40}
        aria-label={`Map of ${VENUE}. Arrow keys move from seat to seat, Enter zooms in, Escape zooms out.`} onKeyDown={onKeyDown} onClick={onClick}
        onPointerDown={(e) => { drag.current = { x: e.clientX, y: e.clientY, cx: zoom.x, cy: zoom.y, moved: false }; }} onPointerMove={onPointerMove}
        onPointerCancel={() => { drag.current = undefined; setDragging(false); }}>
        <g className="room-view" style={{ transform: `translate(${MID.x}px, ${MID.y}px) scale(${zoom.k}) translate(${-zoom.x}px, ${-zoom.y}px)` }}>
          <g aria-hidden="true">
            <path className="stage-front" d={stageFront} />
            <text className="stage-name" x="500" y="74" textAnchor="middle">STAGE</text>
            {row && <path className="room-band" d={rowArc(row)} />}
          </g>
          {rows.map((r) => <Row key={r.row} row={r.row} spots={r.spots} seats={r.seats} twice={twice} names={names} selected={selected?.[0] === r.row ? selected : undefined} stop={stop[0] === r.row ? stop : undefined} />)}
          <g aria-hidden="true" className="room-letters">
            {byRow.map((r) => [r.left, r.right].map((p, i) => <text key={r.row + i} className={r.row === row ? "is-chosen" : ""} x={p.x} y={p.y} dy=".35em" textAnchor="middle" onClick={(e) => { e.stopPropagation(); onRow(r.row === row ? undefined : r.row); }}>{r.row}</text>))}
          </g>
          {at && <g aria-hidden="true" className="room-mark" style={{ transform: `translate(${at.x}px, ${at.y}px)` }}>
            <circle r={at.r + 1 + 2.5 / zoom.k} />
            <text textAnchor="middle" style={{ transform: `translateY(${-at.r - 7}px) scale(${1 / zoom.k})` }}>{at.id}</text>
          </g>}
        </g>
      </svg>
    </div>
  );
}
