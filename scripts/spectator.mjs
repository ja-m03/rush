// A spectator without a page: its own few lines for the same rules, so that a
// mistake in the page's reducer is not repeated here.
import { createHash } from "node:crypto";
import { expect, get, sleep } from "./lib.mjs";

const line = (s) => `${s.seatId} ${s.state} ${s.version} ${s.holdId || "-"} ${s.buyer || "-"}\n`;

export class Spectator {
  constructor(origin, runId) {
    Object.assign(this, { origin, runId, cursor: 0, seats: new Map(), events: [], known: 0, connections: 0, resyncs: 0, claims: 0, heard: performance.now() });
  }

  /** Starts from the service's current list of seats, or from nothing to get every event. */
  async begin({ fromNothing = false } = {}) {
    const { status, body } = await get(`${this.origin}/v1/runs/${this.runId}/snapshot`);
    expect(status === 200, `the snapshot answered ${status}`);
    this.startedAt = body.startedAt;
    this.seats = new Map(body.seats.map((s) => [s.seatId, fromNothing ? { seatId: s.seatId, state: "AVAILABLE", version: 0 } : s]));
    if (!fromNothing) { this.cursor = Number(body.cursor); this.claims = body.counts.claims; }
    return this;
  }

  take(m) {
    this.heard = performance.now();
    expect(m.schema === 1 && m.runId === this.runId, `a message for ${m.runId}`);
    if (m.type === "resync") { this.resyncs++; throw new Error(`told to start over: ${m.reason}`); }
    for (const e of m.events ?? []) {
      const cursor = Number(e.cursor), seat = this.seats.get(e.seatId);
      if (cursor <= this.cursor) { this.known++; continue; }
      expect(cursor === this.cursor + 1, `event ${cursor} after ${this.cursor}`);
      expect(e.version === seat.version + 1 && e.from === seat.state, `${e.seatId}: ${e.from} version ${e.version} after ${JSON.stringify(seat)}`);
      const free = e.to === "AVAILABLE";
      this.seats.set(e.seatId, { seatId: e.seatId, state: e.to, version: e.version, ...(free ? {} : { holdId: e.holdId, buyer: e.buyer }) });
      if (e.from === "AVAILABLE") this.claims++;
      this.cursor = cursor;
      this.events.push({ ...e, receivedAt: Date.now() });
    }
  }

  /** Watches until done() says so or the connection ends. Resolves to why. */
  watch(done = () => false) {
    this.connections++;
    return new Promise((ok, fail) => {
      const ws = new WebSocket(`${this.origin.replace("http", "ws")}/v1/runs/${this.runId}/stream?after=${this.cursor}`);
      const end = (why) => { ws.onmessage = ws.onclose = ws.onerror = null; ws.close(); this.leave = undefined; this.open = false; ok(why); };
      this.leave = () => end("left");
      ws.onopen = () => { this.open = true; };
      // Without a connection Node reports an error and no close. Otherwise the close follows.
      ws.onerror = () => { if (!this.open) end("no connection"); };
      ws.onclose = ({ code }) => end(code);
      ws.onmessage = ({ data }) => {
        try { this.take(JSON.parse(data)); } catch (error) { ws.onclose = null; ws.close(); return fail(error); }
        if (done(this)) end("done");
      };
    });
  }

  /** Stays through broken connections, each time from where it was. */
  async stay(done) {
    for (;;) {
      if ((await this.watch(done)) === "done") return this;
      await sleep(50);
    }
  }

  digest() {
    return createHash("sha256").update([...this.seats.values()].sort((a, b) => (a.seatId < b.seatId ? -1 : 1)).map(line).join("")).digest("hex");
  }

  /** How long after the decision this process had each event. All clocks are this computer's. */
  lag() {
    const ms = this.events.map((e) => ({ log: Date.parse(e.visibleAt) - Date.parse(e.decidedAt), here: e.receivedAt - Date.parse(e.visibleAt), all: e.receivedAt - Date.parse(e.decidedAt) }));
    const at = (k, q) => ms.map((x) => x[k]).sort((a, b) => a - b)[Math.min(Math.floor(q * ms.length), ms.length - 1)] ?? null;
    return { events: ms.length, decidedToReadableMs: { p50: at("log", 0.5), p95: at("log", 0.95) }, readableToHereMs: { p50: at("here", 0.5), p95: at("here", 0.95) }, decidedToHereMs: { p50: at("all", 0.5), p95: at("all", 0.95), max: at("all", 1) } };
  }
}
