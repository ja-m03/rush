import { type Io, browser, follow, type LinkState } from "./link";
import { apply, digest, parseMessage, parseSnapshot, type View } from "./stream";

export interface Lag { count: number; toLogMs: number; toHereMs: number; medianMs: number; slowestMs: number }
/** What a page needs to show, including how well it is informed. */
export interface Watched {
  link: LinkState; view?: View; received: number;
  known: number;   // came again and changed nothing
  gaps: number;    // something was missing, so it was asked for again
  resyncs: number; // started over from a snapshot
  /** The cursor up to which these seats were compared with the service's own. */
  checked?: number;
  heardAt?: number; lag?: Lag;
}

const median = (sorted: number[]) => sorted[Math.floor((sorted.length - 1) / 2)] ?? 0;

/** Watches one run. Bookings never depend on it. */
export function watchRun(runId: string, show: (w: Watched) => void,
  { read, now = Date.now, io = browser }: { read: (path: string) => Promise<unknown>; now?: () => number; io?: Io }): () => void {
  let w: Watched = { link: "connecting", received: 0, known: 0, gaps: 0, resyncs: 0 };
  let stale = true, over = false, comparing = false, tries = 0;
  const toLog: number[] = [], toHere: number[] = [], total: number[] = []; // of the last thousand changes
  let slowest = 0;
  const set = (change: Partial<Watched>) => { w = { ...w, ...change }; if (!over) show(w); };
  const snapshot = async () => parseSnapshot(await read(`/v1/runs/${runId}/snapshot`), runId);

  /** While nothing new comes, make sure that nothing went wrong unnoticed. */
  const compare = async () => {
    if (comparing || !w.view || w.checked === w.view.cursor) return;
    comparing = true;
    try {
      const theirs = await snapshot(), mine = w.view;
      if (theirs.cursor === mine.cursor) {
        if ((await digest(mine.seats.values())) === theirs.digest && mine.counts.claims === theirs.counts.claims) set({ checked: mine.cursor });
        else if (w.view === mine) set({ view: theirs, checked: undefined, resyncs: w.resyncs + 1 });
      }
    } catch { /* the next sign of life tries again */ } finally { comparing = false; }
  };

  const stop = follow({
    path: () => `/v1/runs/${runId}/stream?after=${w.view!.cursor}`,
    async prepare() {
      // After a break the log continues where we were. Only if that fails
      // again and again is a snapshot read, so the seats go on even where
      // WebSocket does not work.
      if (!stale && ++tries < 3) return;
      const view = await snapshot();
      if (over) return;
      set({ resyncs: w.view ? w.resyncs + 1 : 0, view: !w.view || stale || view.cursor > w.view.cursor ? view : w.view, heardAt: now() });
      stale = false;
    },
    receive(raw) {
      let m, r;
      try {
        m = parseMessage(raw, runId);
        r = m.type === "events" ? apply(w.view!, m.events) : undefined;
      } catch { stale = true; return false; }
      tries = 0;
      if (m.type === "resync") { stale = true; return false; }
      const at = now();
      for (const e of r?.applied ?? []) {
        const decided = Date.parse(e.decidedAt), visible = Date.parse(e.visibleAt);
        toLog.push(visible - decided); toHere.push(at - visible); total.push(at - decided);
        slowest = Math.max(slowest, at - decided);
      }
      for (const a of [toLog, toHere, total]) a.splice(0, a.length - 1000);
      const gap = r ? r.gap : m.type === "beat" && m.cursor > w.view!.cursor;
      const sorted = (all: number[]) => all.toSorted((a, b) => a - b), news = !!r?.applied.length;
      set({
        view: r?.view ?? w.view, heardAt: at, received: w.received + (r?.applied.length ?? 0), known: w.known + (r?.known ?? 0), gaps: w.gaps + (gap ? 1 : 0),
        ...(news ? { lag: { count: total.length, toLogMs: median(sorted(toLog)), toHereMs: median(sorted(toHere)), medianMs: median(sorted(total)), slowestMs: slowest } } : {}),
      });
      if (m.type === "beat" && !gap) void compare();
      return !gap; // connecting again brings what is missing
    },
    state: (link) => { if (link !== w.link) set({ link }); },
  }, io);
  return () => { over = true; stop(); };
}
