import { expect, it } from "vitest";
import { begin, ending, explain, type Lab, move, next, over, PEOPLE, phases, play, schedules } from "../src/lib/lab";

it("without protection the order of events decides: some sell twice, some do not", () => {
  const all = schedules("baseline");
  expect(all).toHaveLength(6);
  // It goes wrong exactly when both have looked before anybody has booked.
  for (const s of all) expect(s.ending, s.moves.join()).toBe(s.moves[0] !== s.moves[1] ? "two-orders" : "one-order");
  expect(all.filter((s) => s.ending === "two-orders")).toHaveLength(4);
});

it("with protection every order of events ends with one order", () => {
  const all = schedules("protected");
  expect(all.length).toBeGreaterThan(6);
  expect(new Set(all.map((s) => s.moves.join())).size).toBe(all.length);
  for (const s of all) expect(s.ending, s.moves.join()).toBe("one-order");
  // Either of them can win, and somebody really has to wait in some of them.
  const last = all.map((s) => play("protected", s.moves).at(-1)!);
  expect(new Set(last.map((l) => l.orders[0])).size).toBe(2);
  expect(all.some((s) => play("protected", s.moves).some((l) => PEOPLE.some((w) => l.people[w].phase === "in-line")))).toBe(true);
});

it("the row never belongs to two, and a buyer with an order is the owner", () => {
  for (const s of schedules("protected")) for (const lab of play("protected", s.moves)) {
    const holders = PEOPLE.filter((w) => lab.people[w].phase === "has-row");
    expect(holders).toEqual(lab.row ? [lab.row] : []);
    expect(lab.orders).toEqual(lab.seat.owner ? [lab.seat.owner] : []);
  }
});

it("the seat alone does not show that it was sold twice", () => {
  const end = play("baseline", ["mara", "jonah", "mara", "jonah"]).at(-1)!;
  expect(end.seat.owner).toBe("jonah");
  expect(end.orders).toEqual(["mara", "jonah"]);
});

it("never changes a state it has shown, so going back is exact", () => {
  const before = begin("protected"), copy = structuredClone(before);
  move(before, "mara");
  expect(before).toEqual(copy);
  const moves = ["mara", "jonah", "jonah", "mara", "jonah", "mara"] as const;
  const all = play("protected", moves);
  for (let n = 0; n <= moves.length; n++) expect(play("protected", moves.slice(0, n)).at(-1)).toEqual(all[n]);
});

it("explains every state that can be reached, and nobody can move out of turn", () => {
  const seen = new Set<string>(), said = new Set<string>();
  for (const mode of ["baseline", "protected"] as const) for (const s of schedules(mode)) for (const lab of play(mode, s.moves)) {
    for (const w of PEOPLE) {
      seen.add(lab.people[w].phase);
      expect(phases[lab.people[w].phase].means(w).length).toBeGreaterThan(20);
      if (!next(lab, w)) expect(() => move(lab, w)).toThrow("nothing to do");
    }
    const text = explain(lab as Lab);
    expect(text).toMatch(/\.$/);
    expect(text).not.toMatch(/undefined/);
    said.add(text);
    expect(ending(lab) === "open").toBe(!over(lab));
  }
  expect([...seen].sort()).toEqual(Object.keys(phases).sort());
  expect(said.size).toBeGreaterThan(15);
});
