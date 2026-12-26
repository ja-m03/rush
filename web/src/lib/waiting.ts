// A recorded waiting room, checked at run time, and what it looked like at any
// moment. contracts/waiting-room.schema.json is the published description.
export type Ending = "LEFT" | "LAPSED" | "SERVED" | "SOLD_OUT";
export interface Ticket { ticket: number; buyerId: string; state: Ending; joinedUs: number; calledUs?: number; closedUs: number }
export interface Sale { orderId: string; buyerId: string; seatId: string; atUs: number }
export interface Moment { atUs: number; kind: "line.full" | "jump.refused" | "sold_out.at_door"; buyerId: string }
export interface Room {
  schema: 1; kind: "rush.waiting-room"; source: "measured" | "fixture"; runId: string; event: string; venue: string;
  recordedAt: string; revision: string; environment: { topology: string };
  slots: number; waitingLimit: number; grantTtlMs: number; seats: string[];
  buyers: { buyerId: string; alias: string; name: string }[];
  tickets: Ticket[]; sales: Sale[]; moments: Moment[]; endUs: number;
}

/** One buyer with everything that happened to them. */
export interface Person { id: string; name: string; ticket?: Ticket; sale?: Sale; moments: Moment[] }

function need(ok: unknown, why: string): asserts ok {
  if (!ok) throw new Error(`This recording is damaged: ${why}.`);
}

/** Refuses a recording that breaks the rule it is supposed to show, or whose separate check did not pass. */
export function parseRoom(raw: unknown, check: unknown): Room {
  const r = raw as Room, report = check as { runId?: string; verdict?: string; checks?: { id: string; ok: boolean }[] };
  need(r?.schema === 1 && r.kind === "rush.waiting-room", "unknown format");
  need(r.source === "measured" || r.source === "fixture", "unknown source");
  need(report?.runId === r.runId, "the check describes another run");
  need(report.verdict === "ONE_WINNER" && report.checks?.some((c) => c.id === "LINE" && c.ok), "its check did not pass");
  const known = new Set(r.buyers.map((b) => b.buyerId));
  need([...r.tickets, ...r.sales, ...r.moments].every((x) => known.has(x.buyerId)), "it names an unknown buyer");
  need(r.buyers.every((b) => [...r.tickets, ...r.moments].some((x) => x.buyerId === b.buyerId)), "a buyer never showed up");
  need(new Set(r.tickets.map((t) => t.buyerId)).size === r.tickets.length, "a buyer has two tickets");
  let called = 0;
  r.tickets.forEach((t, i) => {
    need(t.ticket === i + 1, "ticket numbers have gaps");
    need(i === 0 || t.joinedUs >= r.tickets[i - 1]!.joinedUs, "tickets are not in the order of joining");
    need(t.joinedUs <= (t.calledUs ?? t.joinedUs) && (t.calledUs ?? 0) <= t.closedUs && t.closedUs <= r.endUs, `time runs backwards for ticket ${t.ticket}`);
    if (t.calledUs === undefined) return;
    need(t.calledUs >= called, `ticket ${t.ticket} was called before somebody in front`);
    called = t.calledUs;
    need(r.tickets.filter((o) => o.calledUs !== undefined && o.calledUs <= t.calledUs! && o.closedUs > t.calledUs!).length <= r.slots, "more people were shopping than allowed");
  });
  need(new Set(r.sales.map((s) => s.seatId)).size === r.sales.length, "a seat was sold twice");
  for (const s of r.sales) need(r.tickets.some((t) => t.buyerId === s.buyerId && t.calledUs !== undefined && t.calledUs <= s.atUs), `${s.seatId} was sold to somebody who was never called`);
  return r;
}

/** In the order of the tickets. Whoever never got one comes last. */
export function people(room: Room): Person[] {
  return room.buyers.map((b) => ({
    id: b.buyerId, name: b.name, ticket: room.tickets.find((t) => t.buyerId === b.buyerId),
    sale: room.sales.find((s) => s.buyerId === b.buyerId), moments: room.moments.filter((m) => m.buyerId === b.buyerId),
  })).sort((a, b) => (a.ticket?.ticket ?? 1e9) - (b.ticket?.ticket ?? 1e9));
}

export type Phase = "away" | "waiting" | "shopping" | "done";
export const phaseOf = (p: Person, us: number): Phase =>
  !p.ticket || us < p.ticket.joinedUs ? "away" : us >= p.ticket.closedUs ? "done" : p.ticket.calledUs !== undefined && us >= p.ticket.calledUs ? "shopping" : "waiting";

export function countsAt(room: Room, us: number) {
  const phases = people(room).map((p) => phaseOf(p, us));
  return {
    waiting: phases.filter((p) => p === "waiting").length, shopping: phases.filter((p) => p === "shopping").length,
    sold: room.sales.filter((s) => s.atUs <= us).length,
  };
}

/** Every time something changed, once, in order. */
export const changes = (room: Room) => [...new Set([
  ...room.tickets.flatMap((t) => [t.joinedUs, t.calledUs ?? t.joinedUs, t.closedUs]), ...room.sales.map((s) => s.atUs), ...room.moments.map((m) => m.atUs), room.endUs,
])].sort((a, b) => a - b);

/** A purchase is over when it is paid, which can be after the turn has ended. */
export const over = (p: Person, us: number) => (p.sale ? us >= p.sale.atUs : phaseOf(p, us) === "done");

/** How it ended, in words. Never only by color. */
export function ending(p: Person): string {
  if (p.sale) return `Got ${p.sale.seatId}`;
  if (!p.ticket) return p.moments.some((m) => m.kind === "sold_out.at_door") ? "Sold out" : "Never got in";
  return { LEFT: "Left", LAPSED: "Ran out of time", SERVED: "Bought", SOLD_OUT: "Sold out" }[p.ticket.state];
}

export interface Told { title: string; text: string; tone: "plain" | "turn" | "good" | "end"; ref?: string }

/** What the service had told one person by this moment. */
export function toldAt(room: Room, p: Person, us: number): Told {
  const seconds = room.grantTtlMs / 1000, phase = phaseOf(p, us);
  const last = p.moments.filter((m) => m.atUs <= us).at(-1);
  if (p.sale && us >= p.sale.atUs) return { title: `Seat ${p.sale.seatId}`, text: "Paid and confirmed.", tone: "good", ref: p.sale.orderId };
  if (phase === "away") {
    if (last?.kind === "sold_out.at_door") return { title: "Sold out", text: "Every seat is sold.", tone: "end" };
    return last ? { title: "The line is full", text: "No ticket yet. Try again in a second. This says nothing about the seats.", tone: "end" }
      : { title: "Not here yet", text: `Arrives after ${(Math.min(p.ticket?.joinedUs ?? Infinity, p.moments[0]?.atUs ?? Infinity) / 1e6).toFixed(2)} s.`, tone: "plain" };
  }
  const number = `Ticket ${p.ticket!.ticket}`;
  if (phase === "shopping") return { title: `${number}: your turn`, text: `You have ${seconds} seconds to choose a seat.`, tone: "turn" };
  if (phase === "waiting") {
    const ahead = room.tickets.filter((t) => t.ticket < p.ticket!.ticket && phaseOf({ ticket: t } as Person, us) === "waiting").length;
    const place = ahead === 0 ? "You are next." : `${ahead} ${ahead === 1 ? "person" : "people"} ahead of you.`;
    return { title: number, text: last?.kind === "jump.refused" ? `It is not your turn yet, so no seat. ${place}` : place, tone: "plain" };
  }
  if (p.sale) return { title: "Your turn is over", text: "The seat you are paying for stays yours.", tone: "plain" };
  return { tone: "end", ...{
    LEFT: { title: "You left", text: "Your place went to the next person." },
    LAPSED: { title: "Your time is up", text: `The ${seconds} seconds passed without a seat. Join again for a new ticket at the end.` },
    SERVED: { title: "Bought", text: "Paid and confirmed." },
    SOLD_OUT: { title: "Sold out", text: p.ticket!.calledUs === undefined ? "Every seat went to people ahead of you." : "The last seat went while you were choosing." },
  }[p.ticket!.state] };
}
