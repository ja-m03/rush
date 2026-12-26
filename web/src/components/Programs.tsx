import { type Drill, links, type Part, partNames } from "@/lib/drills";

// Two rows of five, so that no line has to pass behind a program it is not about.
const places: Record<Part, readonly [column: number, row: number]> = {
  buyers: [1, 1], api: [2, 1], database: [3, 1], worker: [4, 1], provider: [5, 1], spectator: [1, 2], cache: [2, 2], spare: [4, 2], harness: [5, 2],
};
const x = (p: Part) => places[p][0] * 20 - 10, y = (p: Part) => places[p][1] * 50 - 25;

/** Which programs had something to do with this run. Only what left a trace in
 *  its evidence is lit, and the count says how much. */
export function Programs({ drill, active }: { drill: Drill; active?: Part }) {
  const count = new Map(drill.parts.map((p) => [p.id, p]));
  const lit = (p: Part) => count.get(p)!.count > 0;
  return (
    <div className="programs">
      <svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
        {links.map(([a, b]) => <path key={a + b} className={lit(a) && lit(b) ? "is-lit" : undefined} d={`M${x(a)},${y(a)}L${x(b)},${y(b)}`} />)}
      </svg>
      <ul>{(Object.keys(places) as Part[]).map((p) => (
        <li key={p} data-part={p} className={`${lit(p) ? "is-lit" : ""} ${p === active ? "is-active" : ""}`} style={{ gridColumn: places[p][0], gridRow: places[p][1] }} aria-current={p === active ? "step" : undefined}>
          <b>{partNames[p].name}</b><small>{partNames[p].is}</small>
          <span>{lit(p) ? count.get(p)!.did : `Not involved. ${count.get(p)!.did}`}</span>
        </li>))}</ul>
    </div>
  );
}
