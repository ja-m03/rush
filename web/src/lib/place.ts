// Where a visitor is: which recording, which moment, which seat, which stop of
// the tour. The address of the page says it, so a reload or a shared link leads
// back to the same picture. Everything in an address may be nonsense and is
// checked. Nothing from it is ever shown again as text.
import { useEffect, useRef, useSyncExternalStore } from "react";
import { type Card, card, catalog, largest, type Scene } from "./recording";

export interface Place { run?: string; step?: number; ms?: number; seat?: string; tour?: number }
/** step counts steps, ms is time since the start of the recording. Without one it is the usual beginning. */
const stepped: Record<Scene, boolean> = { duel: true, drill: true, line: false, crowd: false };
export const NO_SEAT = "none";

export interface Stop { scene: Scene; run: string; does: string }
/** The last stop shows the largest crowd this copy of the page has. */
export const stops: readonly Stop[] = [
  { scene: "duel", run: "duel-baseline", does: "Start the tour" }, { scene: "duel", run: "duel-protected", does: "Run with protection" },
  { scene: "drill", run: "drills/lost-reply", does: "Lose the reply" }, { scene: "crowd", run: largest?.name ?? "audience-smoke", does: "Zoom out to a whole sale" },
];
const fitsStop = (tour: number, c: Card) => { const s = stops[tour - 1]!; return s.scene === c.scene && (c.scene !== "duel" || s.run === c.name); };

const names = { run: "the recording", step: "the step", ms: "the time", seat: "the seat", tour: "the stop of the tour" } as const;
type Key = keyof typeof names;

/** Reads an address. What cannot be meant is left out and named in ignored. */
export function parsePlace(search: string): { place: Place; ignored: string[] } {
  const q = new URLSearchParams(search.slice(0, 2000)), place: Place = {}, ignored: Key[] = [];
  const read = <T>(key: Key, parse: (raw: string) => T | undefined): T | undefined => {
    const all = q.getAll(key);
    if (!all.length) return undefined;
    const value = all.length === 1 ? parse(all[0]!) : undefined;
    if (value === undefined) ignored.push(key);
    return value;
  };
  place.tour = read("tour", (s) => (/^[1-4]$/.test(s) ? Number(s) : undefined));
  let of = read("run", (s) => { const c = catalog.find((x) => x.name === s); return c && (!place.tour || fitsStop(place.tour, c)) ? c : undefined; });
  if (!of && place.tour) of = card(stops[place.tour - 1]!.run);
  const wrongRun = ignored.includes("run"); // then its moment means nothing either
  const whole = (max: number) => (s: string) => (/^(0|[1-9]\d{0,6})$/.test(s) && Number(s) <= max ? Number(s) : undefined);
  place.step = read("step", (s) => (of && !wrongRun && stepped[of.scene] ? whole(999)(s) : undefined));
  place.ms = read("ms", (s) => (of && !wrongRun && !stepped[of.scene] ? whole(3_600_000)(s) : undefined));
  place.seat = read("seat", (s) => (of?.scene === "crowd" && !wrongRun && (s === NO_SEAT || /^[A-Y]-(0[1-9]|[1-3]\d|40)$/.test(s)) ? s : undefined));
  place.run = of?.name;
  return { place: Object.fromEntries(Object.entries(place).filter(([, v]) => v !== undefined)), ignored: ignored.map((k) => names[k]) };
}

export function formatPlace(p: Place): string {
  const q = new URLSearchParams();
  for (const k of ["tour", "run", "step", "ms", "seat"] as const) if (p[k] !== undefined) q.set(k, String(p[k]));
  const text = q.toString().replaceAll("%2F", "/");
  return text && `?${text}`;
}

/** What the page was told to show. id grows with every new wish. play starts it, up to a step if one is given. */
export interface Arrival { id: number; place: Place; play?: true | number }
interface State { arrival: Arrival; place: Place; notice?: string }
const START: State = { arrival: { id: 0, place: {} }, place: {} };
let state = START, timer: ReturnType<typeof setTimeout> | undefined, written = 0, address = "";
const listeners = new Set<() => void>();
const set = (next: Partial<State>) => { state = { ...state, ...next }; for (const l of listeners) l(); };
const subscribe = (l: () => void) => { listeners.add(l); return () => { listeners.delete(l); }; };
const pick = <T,>(of: (s: State) => T) => useSyncExternalStore(subscribe, () => of(state), () => of(START));

export const useArrival = () => pick((s) => s.arrival);
/** Which recording the address follows. */
export const useRun = () => pick((s) => s.place.run);
export const useNotice = () => pick((s) => s.notice);
export const useTour = () => pick((s) => s.place.tour);
export const say = (notice?: string) => set({ notice });
export const link = () => `${location.origin}${location.pathname}${formatPlace(state.place)}`;

/** Browsers allow about a hundred changes of the address in half a minute, so
 *  a moving picture writes it three times a second at most, and where it stops. */
function write(push = false) {
  clearTimeout(timer);
  const wait = push ? 0 : written + 330 - Date.now(), now = () => {
    written = Date.now(); address = formatPlace(state.place);
    history[push ? "pushState" : "replaceState"](push ? null : history.state, "", `${location.pathname}${address}${state.place.run ? "" : location.hash}`);
  };
  if (wait <= 0) now(); else timer = setTimeout(now, wait);
}

/** Goes somewhere, as if by a link. The back button returns. */
export function go(place: Place, play?: true | number, push = true) {
  set({ arrival: { id: state.arrival.id + 1, place, play }, place, notice: undefined });
  write(push);
}
/** A visitor touched something, so the address now follows that recording. Without a name it follows nothing. */
export function follow(run?: string) {
  if (state.place.run === run) return;
  const c = run ? card(run) : undefined, { tour } = state.place;
  const stop = c && tour && (fitsStop(tour, c) ? tour : stops.findIndex((s) => s.run === run) + 1);
  set({ place: c ? { run, ...(stop ? { tour: stop } : {}) } : {} });
  write();
}
/** Writes the moment of the recording that the address follows. Others are not heard. */
export function note(run: string | undefined, at: Pick<Place, "step" | "ms" | "seat">) {
  if (!run || state.place.run !== run) return;
  if ((["step", "ms", "seat"] as const).every((k) => state.place[k] === at[k])) return;
  state = { ...state, place: { ...state.place, ...at } }; // nobody draws this, so nobody is told
  write();
}

/** What a link named is there now, so the page may be seen. */
export const arrived = () => document.documentElement.classList.remove("arriving");

let began = false;
/** Once for the page: reads the address now, and again when somebody uses the back button. */
export function usePlaces() {
  useEffect(() => {
    const read = () => {
      if (began && location.search === address) return; // only a jump within the page
      began = true; address = location.search;
      const { place, ignored } = parsePlace(location.search);
      if (!place.tour) arrived();
      if (!ignored.length && !place.run && !state.place.run) return;
      go(place, undefined, false);
      if (ignored.length) say(`Part of this link makes no sense and was left out: ${ignored.join(", ")}. ${place.run ? "The rest is shown." : "This is the page as it usually begins."}`);
    };
    if (!began) read();
    window.addEventListener("popstate", read);
    return () => window.removeEventListener("popstate", read);
  }, []);
}

/** Calls back when the page is told to show a recording of this scene. */
export function useArrivals(scene: Scene, then: (a: Arrival & { card: Card }) => void) {
  const a = useArrival(), last = useRef(0), call = useRef(then);
  call.current = then;
  useEffect(() => {
    if (a.id === last.current) return;
    last.current = a.id;
    const c = a.place.run ? card(a.place.run) : undefined;
    if (c?.scene === scene) call.current({ ...a, card: c });
  }, [a, scene]);
}
/** A menu link scrolls to where a section is when it is clicked. Sections on the
 *  way get their content only then and may push it further down, so once the
 *  page has come to rest it looks again. Whoever scrolls meanwhile is left alone. */
export function useJumps() {
  useEffect(() => {
    let timer: ReturnType<typeof setInterval> | undefined;
    const stop = () => clearInterval(timer);
    const jump = () => {
      stop();
      const to = /^#[a-z]+$/.test(location.hash) ? document.getElementById(location.hash.slice(1)) : null;
      if (!to) return;
      let last = NaN, calm = 0, looks = 0;
      timer = setInterval(() => {
        const at = to.getBoundingClientRect().top, end = scrollY + innerHeight >= document.documentElement.scrollHeight - 2;
        calm = Math.abs(at - last) < 1 ? calm + 1 : 0; last = at;
        if (calm >= 2 && Math.abs(at) > 40 && !end) { to.scrollIntoView({ block: "start", behavior: "instant" }); calm = 0; }
        if (calm >= 5 || ++looks > 40) stop();
      }, 100);
    };
    const theirs = ["wheel", "touchstart", "keydown", "pointerdown"] as const;
    if (location.hash) jump();
    window.addEventListener("hashchange", jump);
    for (const t of theirs) window.addEventListener(t, stop, { passive: true });
    return () => { stop(); window.removeEventListener("hashchange", jump); for (const t of theirs) window.removeEventListener(t, stop); };
  }, []);
}
/** Brings a section into view, also while its content is still growing. */
export function show(id: string) {
  const e = document.getElementById(id);
  e?.scrollIntoView({ block: "start", behavior: "instant" });
}
