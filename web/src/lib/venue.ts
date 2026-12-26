// The room is drawn from pier-09.json: curved rows, split by radial aisles.
// A seat's name is all it takes to know where it is, and the other way around.
import plan from "./pier-09.json";

const { centre, blocks, seat, rows } = plan;
export const ROWS = rows.names;
export const SEATS_PER_ROW = blocks.count * blocks.seats;
export const VIEW = plan.view;
export const VENUE = plan.name;

export interface SeatSpot { id: string; row: string; number: number; block: number; x: number; y: number; r: number }

const round = (n: number) => Math.round(n * 100) / 100; // identical on server and client
const middle = (SEATS_PER_ROW + 1) / 2, middleBlock = (blocks.count - 1) / 2;
const degrees = (number: number) => (number - middle) * seat.angle + (Math.floor((number - 1) / blocks.seats) - middleBlock) * blocks.aisle;
const at = (radius: number, deg: number) => {
  const a = (deg * Math.PI) / 180;
  return { x: round(centre.x + radius * Math.sin(a)), y: round(centre.y + radius * Math.cos(a)) };
};

export const seatId = (row: string, number: number) => `${row}-${String(number).padStart(2, "0")}`;

function place(row: number, number: number): SeatSpot {
  return {
    id: seatId(ROWS[row]!, number), row: ROWS[row]!, number, block: Math.floor((number - 1) / blocks.seats) + 1,
    ...at(rows.firstRadius + row * rows.gap, degrees(number)), r: round(seat.radius + row * seat.growth),
  };
}

export const allSeats: readonly SeatSpot[] = [...ROWS].flatMap((_, row) => Array.from({ length: SEATS_PER_ROW }, (_, i) => place(row, i + 1)));
const byId = new Map(allSeats.map((s) => [s.id, s]));

export function seatSpot(id: string): SeatSpot {
  const spot = byId.get(id);
  if (!spot) throw new Error(`no such seat: ${id}`);
  return spot;
}

/** The seat at a point of the drawing. reach is how far beside a seat still counts. */
export function seatAt(x: number, y: number, reach = 2): SeatSpot | undefined {
  const dx = x - centre.x, dy = y - centre.y;
  const row = Math.round((Math.hypot(dx, dy) - rows.firstRadius) / rows.gap), deg = (Math.atan2(dx, dy) * 180) / Math.PI;
  let best: SeatSpot | undefined, least = Infinity;
  for (const r of [row - 1, row, row + 1]) {
    if (r < 0 || r >= ROWS.length) continue;
    // Within a block seats are evenly spaced, so one guess for each block is enough.
    for (let b = 0; b < blocks.count; b++) {
      const guess = Math.round((deg - (b - middleBlock) * blocks.aisle) / seat.angle + middle);
      const number = Math.min(Math.max(guess, b * blocks.seats + 1), (b + 1) * blocks.seats);
      const spot = byId.get(seatId(ROWS[r]!, number))!, far = Math.hypot(spot.x - x, spot.y - y) - spot.r;
      if (far < least) { best = spot; least = far; }
    }
  }
  return least <= reach ? best : undefined;
}

/** Where a key leads from a seat. Up is toward the stage. Nothing wraps around. */
export function step(from: string, key: string, whole = false): string | undefined {
  const s = seatSpot(from), row = ROWS.indexOf(s.row);
  const to = (r: number, n: number) => seatId(ROWS[Math.min(Math.max(r, 0), ROWS.length - 1)]!, Math.min(Math.max(n, 1), SEATS_PER_ROW));
  switch (key) {
    case "ArrowLeft": return to(row, s.number - 1);
    case "ArrowRight": return to(row, s.number + 1);
    case "ArrowUp": return to(row - 1, s.number);
    case "ArrowDown": return to(row + 1, s.number);
    case "PageUp": return to(row - 5, s.number);
    case "PageDown": return to(row + 5, s.number);
    case "Home": return whole ? to(0, 1) : to(row, 1);
    case "End": return whole ? to(ROWS.length, SEATS_PER_ROW) : to(row, SEATS_PER_ROW);
    default: return undefined;
  }
}

/** The point just past the first or last seat of a row, for its letter. */
export function rowEnd(row: string, side: -1 | 1) {
  const i = ROWS.indexOf(row);
  return at(rows.firstRadius + i * rows.gap, side * (degrees(SEATS_PER_ROW) + 1.35));
}

/** A curve parallel to the rows. */
function arc(radius: number, half: number): string {
  const a = at(radius, -half), b = at(radius, half);
  return `M ${a.x} ${a.y} A ${radius} ${radius} 0 0 0 ${b.x} ${b.y}`;
}
export const stageFront = arc(plan.stage.radius, plan.stage.halfAngle);
export const rowArc = (row: string) => arc(rows.firstRadius + ROWS.indexOf(row) * rows.gap, degrees(SEATS_PER_ROW) + 0.5);
