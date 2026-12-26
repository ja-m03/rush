// The browser model of two buyers and one seat. It is a teaching model: nothing
// here is a measurement and nothing talks to a service. Every state is a value,
// so going back is a lookup, and every possible order of events can be tried.
export type Mode = "baseline" | "protected";
export type Who = "mara" | "jonah";
export const PEOPLE = ["mara", "jonah"] as const;
export const NAMES: Record<Who, string> = { mara: "Mara", jonah: "Jonah" };
const other = (w: Who): Who => (w === "mara" ? "jonah" : "mara");

/** What somebody can do. Without protection it is look and book. With it, book
 *  is split in two: take the seat's row, then decide with the row in hand. */
export type Act = "look" | "book" | "take" | "decide";
export type Phase =
  | "start"       // has not looked yet
  | "saw-free"    // looked, and it was free at that moment
  | "in-line"     // wants the row, and the other buyer has it
  | "has-row"     // nobody else can change the seat now
  | "order"       // told yes
  | "refused";    // told no

export interface Person { phase: Phase }
export interface Lab {
  mode: Mode;
  /** The one row in the database. It remembers only the last owner. */
  seat: { owner?: Who };
  row?: Who; // who has the row locked
  people: Record<Who, Person>;
  orders: readonly Who[]; // orders given out, in order
  last?: { who: Who; act: Act };
}

export const begin = (mode: Mode): Lab => ({ mode, seat: {}, people: { mara: { phase: "start" }, jonah: { phase: "start" } }, orders: [] });

/** What this buyer does next, or undefined if there is nothing to do or it is
 *  not up to them. */
export function next(lab: Lab, who: Who): Act | undefined {
  switch (lab.people[who].phase) {
    case "start": return "look";
    case "saw-free": return lab.mode === "baseline" ? "book" : "take";
    case "has-row": return "decide";
    default: return undefined;
  }
}

export function move(lab: Lab, who: Who): Lab {
  const act = next(lab, who);
  if (!act) throw new Error(`${NAMES[who]} has nothing to do`);
  const put = (phase: Phase, rest: Partial<Lab> = {}): Lab => ({ ...lab, ...rest, people: { ...lab.people, [who]: { phase } }, last: { who, act } });
  switch (act) {
    case "look": return put(lab.seat.owner ? "refused" : "saw-free");
    // The flaw: it writes without asking whether the seat is still free.
    case "book": return put("order", { seat: { owner: who }, orders: [...lab.orders, who] });
    case "take": return lab.row ? put("in-line") : put("has-row", { row: who });
    case "decide": {
      const free = !lab.seat.owner, rival = other(who), waits = lab.people[rival].phase === "in-line";
      const done = put(free ? "order" : "refused", free ? { seat: { owner: who }, orders: [...lab.orders, who] } : {});
      // Whoever waited has the row now.
      return { ...done, row: waits ? rival : undefined, people: waits ? { ...done.people, [rival]: { phase: "has-row" } } : done.people };
    }
  }
}

export const over = (lab: Lab) => PEOPLE.every((w) => !next(lab, w));
export type Ending = "open" | "two-orders" | "one-order";
export const ending = (lab: Lab): Ending => (!over(lab) ? "open" : lab.orders.length > 1 ? "two-orders" : "one-order");

export const play = (mode: Mode, moves: readonly Who[]): Lab[] => {
  const all = [begin(mode)];
  for (const who of moves) all.push(move(all.at(-1)!, who));
  return all;
};

export interface Schedule { moves: readonly Who[]; ending: Ending }
/** Every order in which things can happen, tried out. */
export function schedules(mode: Mode): Schedule[] {
  const found: Schedule[] = [];
  const go = (lab: Lab, moves: Who[]) => {
    const able = PEOPLE.filter((w) => next(lab, w));
    if (!able.length) found.push({ moves, ending: ending(lab) });
    for (const w of able) go(move(lab, w), [...moves, w]);
  };
  go(begin(mode), []);
  return found;
}

/** The button for the next thing somebody does. */
export const doing: Record<Act, string> = { look: "looks at C-07", book: "books C-07", take: "asks for the seat’s row", decide: "checks again and books" };

/** Every state a buyer can be in, in plain words. */
export const phases: Record<Phase, { name: string; means: (who: Who) => string }> = {
  start: { name: "Has not looked yet", means: (w) => `${NAMES[w]} knows nothing about the seat.` },
  "saw-free": { name: "Saw a free seat", means: (w) => `That was true when ${NAMES[w]} looked. It may not be true any more.` },
  "in-line": { name: "Waits for the row", means: (w) => `${NAMES[other(w)]} has the row. ${NAMES[w]} cannot go on until it is given back.` },
  "has-row": { name: "Has the row", means: (w) => `Nobody else can change the seat until ${NAMES[w]} is done.` },
  order: { name: "Has an order", means: (w) => `${NAMES[w]} was told: the seat is yours.` },
  refused: { name: "Was refused", means: (w) => `${NAMES[w]} was told: this seat is taken.` },
};

/** What the last step means. */
export function explain(lab: Lab): string {
  if (!lab.last) return lab.mode === "baseline"
    ? "Two people want C-07. The code looks at the seat, then books it. You decide who goes when."
    : "The same two people. Now the code has to take the seat’s row before it may change it, and only one can have it.";
  const { who, act } = lab.last, me = NAMES[who], rival = NAMES[other(who)], they = lab.people[other(who)].phase;
  switch (act) {
    case "look":
      if (lab.people[who].phase === "refused") return `${me} looks and sees that C-07 is taken. There is nothing left to try.`;
      return they === "saw-free" ? `${me} sees C-07 free, like ${rival} before. Now both of them believe they can have it.` : `${me} sees C-07 free. That is only a look, nothing is reserved.`;
    case "book":
      return lab.orders.length > 1 ? `${me} books C-07 without looking again, so nobody notices ${rival}. Both have an order now, and the seat remembers only ${me}.`
        : they === "saw-free" ? `${me} books C-07. ${rival} has already looked and still believes that it is free.` : `${me} books C-07 before ${rival} has looked.`;
    case "take":
      return lab.people[who].phase === "in-line" ? `${me} asks for the row, but ${rival} has it. The database makes ${me} wait. That is the protection.` : `${me} has the seat’s row. If ${rival} asks for it now, ${rival} has to wait.`;
    case "decide":
      return lab.people[who].phase === "order" ? `${me} checks again with the row in hand. C-07 is still free, so ${me} gets the only order${they === "has-row" ? `, and the row goes to ${rival}` : ""}.`
        : `${me} checks again with the row in hand and sees that ${rival} was first. ${me} is refused, and no second order is written.`;
  }
}
