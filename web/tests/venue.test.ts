import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, it } from "vitest";
import { allSeats, ROWS, rowEnd, seatAt, seatSpot, step, VIEW } from "../src/lib/venue";

it("has exactly 1,000 distinct seats inside the frame", () => {
  expect(allSeats).toHaveLength(1000);
  expect(new Set(allSeats.map((s) => s.id)).size).toBe(1000);
  for (const s of allSeats) {
    expect(s.x - s.r).toBeGreaterThan(0);
    expect(s.x + s.r).toBeLessThan(VIEW.width);
    expect(s.y + s.r).toBeLessThan(VIEW.height);
  }
});

it("draws the seats that the service sells, by the same names", () => {
  const { seats } = JSON.parse(readFileSync(join(import.meta.dirname, "..", "..", "contracts", "manifests", "show.json"), "utf8"));
  expect(allSeats.map((s) => s.id)).toEqual(seats);
});

it("never moves a seat", () => {
  // One hash for all 1,000 places. If it changes, every link to a seat points somewhere else.
  const text = allSeats.map((s) => `${s.id} ${s.x} ${s.y}\n`).join("");
  expect(createHash("sha256").update(text).digest("hex")).toBe("c1c0649511c71e44a671d972c83806e92a1d01a58f30c41b4371e9e1f6a7f9d2");
  expect(seatSpot("C-07")).toMatchObject({ row: "C", number: 7, block: 1 });
  expect(() => seatSpot("Z-01")).toThrow();
  expect(() => seatSpot("C-7")).toThrow();
});

it("never overlaps two seats, and leaves aisles between the blocks", () => {
  for (let i = 0; i < allSeats.length; i++)
    for (let j = i + 1; j < allSeats.length; j++) {
      const a = allSeats[i]!, b = allSeats[j]!, gap = Math.hypot(a.x - b.x, a.y - b.y) - a.r - b.r;
      if (gap < 1) throw new Error(`${a.id} touches ${b.id}`);
    }
  for (const row of ROWS) for (const n of ["10", "20", "30"]) {
    const a = seatSpot(`${row}-${n}`), b = seatSpot(`${row}-${Number(n) + 1}`), c = seatSpot(`${row}-0${1}`), d = seatSpot(`${row}-02`);
    expect(Math.hypot(a.x - b.x, a.y - b.y)).toBeGreaterThan(2 * Math.hypot(c.x - d.x, c.y - d.y));
  }
});

it("finds a seat from any point on it, and from nowhere else", () => {
  for (const s of allSeats)
    for (const [dx, dy] of [[0, 0], [1, 0], [-1, 0], [0, 1], [0, -1], [0.7, 0.7]] as const) expect(seatAt(s.x + dx * s.r, s.y + dy * s.r, 0.1)?.id).toBe(s.id);
  expect(seatAt(500, 74)).toBeUndefined(); // the stage
  expect(seatAt(5, 5)).toBeUndefined();
  const a = seatSpot("M-10"), b = seatSpot("M-11");
  expect(seatAt((a.x + b.x) / 2, (a.y + b.y) / 2)).toBeUndefined(); // an aisle
});

it("finds what a search through all seats would find", () => {
  let random = 11;
  const next = () => (random = (random * 48271) % 2147483647) / 2147483647;
  for (let i = 0; i < 3000; i++) {
    const x = next() * VIEW.width, y = next() * VIEW.height, near = allSeats.map((s) => ({ id: s.id, far: Math.hypot(s.x - x, s.y - y) - s.r })).sort((a, b) => a.far - b.far)[0]!;
    expect(seatAt(x, y, 14)?.id).toBe(near.far <= 14 ? near.id : undefined);
  }
});

it("leads every key to a neighbor and stops at the walls", () => {
  const go = (from: string, ...keys: string[]) => keys.reduce((id, k) => step(id, k)!, from);
  expect(go("C-07", "ArrowRight")).toBe("C-08");
  expect(go("C-07", "ArrowUp", "ArrowUp", "ArrowUp")).toBe("A-07");
  expect(go("C-07", "ArrowDown", "ArrowDown", "ArrowLeft")).toBe("E-06");
  expect(go("C-07", "End", "ArrowRight")).toBe("C-40");
  expect(go("C-07", "Home", "ArrowLeft")).toBe("C-01");
  expect(go("C-07", "PageDown")).toBe("H-07");
  expect([step("C-07", "Home", true), step("C-07", "End", true)]).toEqual(["A-01", "Y-40"]);
  expect(step("C-07", "x")).toBeUndefined();
  for (const s of allSeats) {
    expect(seatSpot(step(s.id, "ArrowDown")!).y).toBeGreaterThanOrEqual(s.y);
    expect(seatSpot(step(s.id, "ArrowRight")!).x).toBeGreaterThanOrEqual(s.x);
  }
});

it("puts a letter beside both ends of every row, on no seat", () => {
  for (const row of ROWS) for (const side of [-1, 1] as const) {
    const p = rowEnd(row, side);
    expect(seatAt(p.x, p.y)).toBeUndefined();
    expect(side * (p.x - seatSpot(`${row}-${side < 0 ? "01" : "40"}`).x)).toBeGreaterThan(8);
  }
});
