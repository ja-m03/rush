import { memo } from "react";
import type { BuyerView, Frame, SeatLook } from "@/lib/playback";
import type { Buyer } from "@/lib/trace";
import { allSeats, seatSpot, stageFront, VIEW } from "@/lib/venue";

const LENS = { x: 500, y: 392, r: 132, zoom: 5.4 };
const MARKERS = [{ x: 158, y: 392, side: 1 }, { x: 842, y: 392, side: -1 }] as const;
const SEAT_RADIUS = 25, NEIGHBOUR = LENS.zoom * 0.8;

const dots = allSeats.map((s) => `M${s.x} ${s.y}h0`).join("");

/** The room never changes, so it renders once. */
const Room = memo(function Room() {
  return (
    <>
      <path className="stage-front" d={stageFront} />
      <text className="stage-name" x="500" y="66" textAnchor="middle">STAGE</text>
      <path className="room-seat" d={dots} />
      <path className="room-seat-inner" d={dots} />
    </>
  );
});

function Neighbours({ seatId }: { seatId: string }) {
  const centre = seatSpot(seatId);
  const near = allSeats.filter((s) => s.id !== seatId && Math.hypot(s.x - centre.x, s.y - centre.y) * LENS.zoom < LENS.r + 30);
  // Leave out seats that would sit under the label.
  const clear = near.filter((s) => {
    const x = (s.x - centre.x) * LENS.zoom, y = (s.y - centre.y) * LENS.zoom, r = s.r * NEIGHBOUR;
    return !(Math.abs(x) < 62 + r && y + r > 44);
  });
  return clear.map((s) => (
    <circle key={s.id} className="lens-seat" cx={(s.x - centre.x) * LENS.zoom} cy={(s.y - centre.y) * LENS.zoom} r={s.r * NEIGHBOUR} />
  ));
}

const looks: Record<SeatLook, string> = { available: "Available", held: "Held", pending: "Paying", confirmed: "Confirmed", disputed: "Sold twice" };

function Seat({ look }: { look: SeatLook }) {
  return (
    <g className={`the-seat is-${look}`}>
      <circle r={SEAT_RADIUS} />
      {look === "held" && <circle className="mark" r="9" />}
      {look === "pending" && <path className="mark" d="M-9 0H9" />}
      {look === "disputed" && <path className="mark" d="M-10 -10L10 10M10 -10L-10 10" />}
    </g>
  );
}

function linkState(view: BuyerView | undefined, look: SeatLook): string {
  if (!view || view.phase === "waiting") return "idle";
  if (view.outcome === "unavailable") return "refused";
  if (view.ref) return look === "disputed" ? "disputed" : "won";
  return "busy";
}

export function Venue({ seatId, buyers, frame }: { seatId: string; buyers: readonly Buyer[]; frame?: Frame }) {
  const spot = seatSpot(seatId);
  const look = frame?.seat ?? "available";
  const label = `Pier 09, 1,000 seats facing a stage. Seat ${seatId} is ${looks[look].toLowerCase()}, wanted by ${buyers.map((b) => b.name).join(" and ")}.`;
  return (
    <svg className="venue" viewBox={`0 0 ${VIEW.width} ${VIEW.height}`} role="img" aria-label={label}>
      <Room />
      <path className="lens-beam" d={`M${spot.x} ${spot.y}L${LENS.x - 104} ${LENS.y - 81}M${spot.x} ${spot.y}L${LENS.x + 38} ${LENS.y - 126}`} />
      <circle className="spot" cx={spot.x} cy={spot.y} r="9" />
      {buyers.map((buyer, i) => {
        const at = MARKERS[i]!;
        const state = linkState(frame?.buyers[buyer.buyerId], look);
        const from = at.x + at.side * 60, to = LENS.x - at.side * (SEAT_RADIUS + 8);
        const stop = state === "refused" ? LENS.x - at.side * (LENS.r + 34) : to;
        return (
          <g key={buyer.buyerId} className={`buyer is-${state}`}>
            <path className="link-back" d={`M${from} ${at.y}H${LENS.x - at.side * LENS.r}`} />
            <circle className="plate" cx={at.x} cy={at.y} r="78" />
            <circle className={`badge badge-${buyer.alias.toLowerCase()}`} cx={at.x} cy={at.y} r="34" />
            <text className={`letter letter-${buyer.alias.toLowerCase()}`} x={at.x} y={at.y} dy="0.36em" textAnchor="middle">{buyer.alias}</text>
            <text className="buyer-name" x={at.x} y={at.y + 62} textAnchor="middle">{buyer.name}</text>
            <path className="link link-outer" data-stop={stop} d={`M${from} ${at.y}H${state === "refused" ? stop : LENS.x - at.side * LENS.r}`} />
            {state === "refused" && <path className="bar" d={`M${stop} ${at.y - 16}v32`} />}
          </g>
        );
      })}
      <clipPath id="lens"><circle r={LENS.r} /></clipPath>
      <g transform={`translate(${LENS.x} ${LENS.y})`}>
        <circle className="lens-glass" r={LENS.r} />
        <g clipPath="url(#lens)">
          <Neighbours seatId={seatId} />
          {buyers.map((buyer, i) => {
            const side = MARKERS[i]!.side, state = linkState(frame?.buyers[buyer.buyerId], look);
            return state === "refused" ? null : (
              <path key={buyer.buyerId} className={`link is-${state}`} d={`M${-side * LENS.r} 0H${-side * (SEAT_RADIUS + 8)}`} />
            );
          })}
        </g>
        <circle className="lens-rim" r={LENS.r} />
        <Seat look={look} />
        <text className="seat-name" y="64" textAnchor="middle">{seatId}</text>
        <text className={`seat-state is-${look}`} y="87" textAnchor="middle">{looks[look]}</text>
      </g>
    </svg>
  );
}
