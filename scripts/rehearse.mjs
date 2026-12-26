// Goes through docs/DEMO.md the way a person would: presses the buttons, runs
// the command, opens the files, and counts the words. It finds out whether the
// demonstration works and fits into its time. It cannot find out whether it is
// told well.
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { Instance } from "./instance.mjs";
import { bin, build, expect, revision, root, run } from "./lib.mjs";
import { mutate } from "./mutate.mjs";
import { buildWeb, livePage } from "./web.mjs";

const pace = 150 / 60; // words in a second, an ordinary speed of talking
const opening = 8; // seconds to change to another file and find the place, assumed and not measured
const file = join(root, "evidence", "rehearsal.json");
const seconds = (at) => (/^(\d+) s$/.exec(at) ? parseInt(at, 10) : at.split(":").reduce((m, s) => m * 60 + Number(s), 0));

/** The table below a heading of DEMO.md. */
export function script(heading) {
  const body = readFileSync(join(root, "docs", "DEMO.md"), "utf8").split(`\n## ${heading}\n`)[1]?.split("\n## ")[0] ?? "";
  return body.split("\n").filter((l) => /^\| \d/.test(l)).map((l) => { const [at, does, says] = l.split("|").slice(1, 4).map((c) => c.trim()); return { at: seconds(at), does, says, words: says.split(/\s+/).length }; });
}

/** Adds what each step needs: talking and doing overlap, so the longer one counts. */
function timed(steps, took, limit, between = 0) {
  let clock = 0;
  const out = steps.map((s, i) => { const speaking = s.words / pace, doing = took[i] / 1000, needs = Math.max(speaking, doing), row = { begins: Math.round(clock * 10) / 10, planned: s.at, does: s.does, words: s.words, speakingSeconds: Math.round(speaking * 10) / 10, doingSeconds: Math.round(doing * 10) / 10 }; clock += needs + between; return row; });
  return { limitSeconds: limit, needsSeconds: Math.round(clock * 10) / 10, words: steps.reduce((n, s) => n + s.words, 0), steps: out };
}

export async function rehearse() {
  const short = script("60 seconds"), long = script("Five minutes");
  expect(short.length === 7 && long.length === 9, `the script has ${short.length} and ${long.length} steps`);
  await Promise.all([build(), buildWeb()]);
  // On throwaway storage, so that somebody's own runs are left alone.
  const stack = await Instance.disposable("rehearsal"), notes = join(root, ".data", "rehearsal.json");
  rmSync(notes, { force: true });
  let minute;
  try {
    await stack.startPostgres();
    await stack.migrate();
    await run(bin("baseline"), ["setup"], { env: stack.toolEnv(), capture: true });
    await stack.startAll();
    await livePage(stack.origin, "e2e/rehearsal.spec.ts", { RUSH_REHEARSAL: notes });
    minute = timed(short, JSON.parse(readFileSync(notes, "utf8")).tookMs, 60);
  } finally { await stack.destroy(); }
  const took = [];
  for (const s of long) {
    const started = performance.now(), sabotage = /^`mutate "(.+)"`$/.exec(s.does)?.[1];
    if (sabotage) { const [r, ...more] = await mutate(sabotage); expect(r?.caught && !more.length, `${sabotage}: ${JSON.stringify(r)}`); s.found = r.reason; }
    else for (const [, target] of s.does.matchAll(/\]\(([^)#]+)[^)]*\)/g)) expect(existsSync(join(root, "docs", target)), `${target} is missing`);
    took.push(performance.now() - started);
  }
  const five = timed(long, took, 300, opening);
  for (const [name, r] of Object.entries({ minute, five })) {
    expect(r.needsSeconds <= r.limitSeconds, `${name} needs ${r.needsSeconds} s of ${r.limitSeconds}`);
    const early = r.steps.filter((s) => Math.abs(s.begins - s.planned) > (r.limitSeconds > 60 ? 20 : 5));
    expect(!early.length, `the times in the script are wrong: ${JSON.stringify(early)}`);
  }
  mkdirSync(dirname(file), { recursive: true });
  const report = { schema: 1, kind: "rush.rehearsal", source: "measured", revision: await revision(), about: "Buttons and the command are real and timed. Words are counted at 150 a minute, and in the five minutes 8 seconds are assumed for changing to each next place. Nobody spoke.", minute, five };
  writeFileSync(file, `${JSON.stringify(report, null, 2)}\n`);
  return { minute: `${minute.needsSeconds} s of 60, ${minute.words} words`, five: `${five.needsSeconds} s of 300, ${five.words} words` };
}
