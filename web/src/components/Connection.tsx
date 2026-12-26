import type { Watched } from "@/lib/spectator";

const ms = (n: number) => `${Math.max(0, Math.round(n))} ms`;
const times = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

/** How well this page is informed, in words. Numbers come from this connection only. */
export function Connection({ link, watched: w }: { link: "live" | "lost" | "connecting"; watched?: Watched }) {
  const heard = w?.heardAt && new Date(w.heardAt).toLocaleTimeString("en-GB");
  return (
    <div className="seats-link">
      <p className={`is-${link}`}><b>{link === "live" ? "Live" : link === "lost" ? "Connection lost, trying again" : "Connecting"}</b>{link === "lost" && heard && <span>Last news at {heard}. The sale goes on without this page.</span>}</p>
      {w && w.received > 0 && w.lag && (
        <p className="legend">{times(w.received, "change", "changes")} arrived here. Half were on this page within {ms(w.lag.medianMs)} of being decided, the slowest took {ms(w.lag.slowestMs)}. Median: {ms(w.lag.toLogMs)} until spectators could read it, then {ms(w.lag.toHereMs)} to this page.</p>)}
      {w && (w.gaps + w.known + w.resyncs > 0 || w.checked !== undefined) && (
        <p className="legend">
          {w.gaps > 0 && `${times(w.gaps, "gap was", "gaps were")} noticed and filled. `}
          {w.known > 0 && `${times(w.known, "change", "changes")} came twice and counted once. `}
          {w.resyncs > 0 && `Started over from a fresh copy ${times(w.resyncs, "time", "times")}. `}
          {w.checked !== undefined && w.checked === w.view?.cursor && `Compared with the service's own list after change ${w.checked}: the same.`}
        </p>)}
    </div>
  );
}
