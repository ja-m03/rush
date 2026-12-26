// Brings verified recordings and real source excerpts into the site.
// Refuses anything that is not measured, that was changed since it was
// recorded, or whose check did not conclude what it is supposed to show.
import { createHash } from "node:crypto";
import { copyFileSync, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { revision } from "../../scripts/lib.mjs";

const web = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const root = resolve(web, "..");
const target = join(web, "public", "recordings");
rmSync(target, { recursive: true, force: true });
mkdirSync(join(web, "src", "generated"), { recursive: true });

const { drills } = JSON.parse(readFileSync(join(root, "contracts", "drills.json"), "utf8"));
const shown = { "duel-baseline": "OVERSOLD", "duel-protected": "ONE_WINNER", "waiting-room": "ONE_WINNER", "audience-smoke": "ONE_WINNER", "audience-stopped": "INCOMPLETE", "audience-show": "ONE_WINNER",
  ...Object.fromEntries(drills.map((d) => [`drills/${d.name}`, "ONE_WINNER"])) };
// The largest recording may be left out, for a smaller site: RUSH_WITHOUT=audience-show
const without = (process.env.RUSH_WITHOUT ?? "").split(",").filter(Boolean);
for (const name of without) if (name !== "audience-show") throw new Error(`RUSH_WITHOUT: the page needs ${name}`);

const sha256 = (raw) => createHash("sha256").update(raw).digest("hex");
const recordings = [];
for (const [name, expected] of Object.entries(shown)) {
  if (without.includes(name)) continue;
  const from = join(root, "evidence", "recordings", name), raw = readFileSync(join(from, "recording.json")), index = JSON.parse(raw);
  const refuse = (why) => { throw new Error(`${name}: ${why}`); };
  if (index.kind !== "rush.recording" || index.name !== name) refuse("its index is about something else");
  if (index.source !== "measured") refuse("it is not a measured run");
  if (index.expected !== expected || index.verdict !== expected) refuse(`verdict ${index.verdict}, expected ${expected}`);
  mkdirSync(join(target, name), { recursive: true });
  for (const f of index.files) {
    if (!/^([a-z0-9-]+\/)?[A-Za-z0-9-]+\.(json|txt)$/.test(f.path) || !existsSync(join(from, f.path))) refuse(`${f.path} is missing`);
    const bytes = readFileSync(join(from, f.path));
    if (bytes.length !== f.bytes || sha256(bytes) !== f.sha256) refuse(`${f.path} was changed after it was recorded`);
    mkdirSync(dirname(join(target, name, f.path)), { recursive: true });
    writeFileSync(join(target, name, f.path), bytes);
  }
  writeFileSync(join(target, name, "recording.json"), raw);
  const trace = JSON.parse(readFileSync(join(from, "trace.json"), "utf8"));
  if (index.scene === "drill" && (trace.stopped || !trace.promises.length || !trace.promises.every((p) => p.ok))) refuse("it did not end as promised");
  recordings.push({ name, scene: index.scene, sha256: sha256(raw), bytes: raw.length, runId: index.runId, recordedAt: index.recordedAt, revision: index.revision, verdict: index.verdict,
    ...(index.scene === "crowd" ? { planned: trace.totals.planned, seats: trace.capacity, complete: index.verdict === "ONE_WINNER" } : {}) });
}
// The page is built with the digest of every index, and each index has those of its files.
writeFileSync(join(web, "src", "generated", "catalog.json"), JSON.stringify({ recordings }, null, 1) + "\n");

const recovery = JSON.parse(readFileSync(join(root, "evidence", "recovery", "recovery.json"), "utf8"));
if (recovery.source !== "measured" || !recovery.cases.length || recovery.cases.some((c) => c.verdict !== "ONE_WINNER"))
  throw new Error("recovery.json is not a measured recording in which every sale recovered");
writeFileSync(join(target, "recovery.json"), JSON.stringify(recovery));
const watched = JSON.parse(readFileSync(join(root, "evidence", "operations", "late-payments.json"), "utf8"));
if (watched.source !== "measured" || !watched.view.payments?.some((p) => p.tookMs > watched.view.lateMs && watched.traces[p.trace]))
  throw new Error("late-payments.json is not a measured recording with a late payment and its trace");
writeFileSync(join(target, "operations.json"), JSON.stringify(watched));

// The fonts ship with the site, so their licenses do too.
const licenses = join(web, "public", "licenses");
mkdirSync(licenses, { recursive: true });
for (const font of ["@fontsource/league-gothic", "@fontsource-variable/archivo", "@fontsource/ibm-plex-mono"])
  copyFileSync(join(web, "node_modules", font, "LICENSE"), join(licenses, `${font.split("/")[1]}.txt`));

/** SQL shown on the page is cut from the code that runs, so it cannot drift. */
function excerpt(file, pattern) {
  const source = readFileSync(join(root, file), "utf8").replaceAll("\r\n", "\n");
  const found = [...source.matchAll(pattern)];
  if (found.length !== 1) throw new Error(`${file}: expected one match for ${pattern}, found ${found.length}`);
  const line = source.slice(0, found[0].index).split("\n").length;
  const sql = found[0][1].split("\n").map((l) => l.trim()).join("\n");
  return { file, line, sql };
}
const go = "internal/booking/commands.go", flawed = "experiments/baseline/baseline.go";
writeFileSync(join(web, "src", "generated", "excerpts.json"), JSON.stringify({
  unsafeRead: excerpt(flawed, /`(SELECT state, version FROM seats[^`]*)`/g),
  unsafeWrite: excerpt(flawed, /`(UPDATE seats SET state = 'CONFIRMED'[^`]*)`/g),
  lock: excerpt(go, /`(SELECT seat_id, version[^`]*FOR UPDATE)`/g),
  guard: excerpt(go, /`(UPDATE seats SET state = 'HELD'[^`]*)`/g),
  rule: excerpt("db/migrations/0005_checkout.sql", /(CREATE UNIQUE INDEX one_active_reservation_per_seat[^;]*;)/g),
}, null, 2) + "\n");
writeFileSync(join(web, "src", "generated", "drills.json"), JSON.stringify(drills, null, 2) + "\n");

/** The tests and the code the page points to come along as they are, so the link always leads to the real one. */
const sources = join(web, "public", "source");
rmSync(sources, { recursive: true, force: true });
mkdirSync(sources, { recursive: true });
function proof(file, test) {
  const lines = readFileSync(join(root, file), "utf8").split("\n"), line = lines.findIndex((l) => l.startsWith(`func ${test}(`)) + 1;
  if (!line) throw new Error(`${file} has no ${test}`);
  return { file, line, test, copy: source(file) };
}
function source(file) {
  const copy = `${file.split("/").at(-1)}.txt`;
  copyFileSync(join(root, file), join(sources, copy));
  return `source/${copy}`;
}
writeFileSync(join(web, "src", "generated", "proofs.json"), JSON.stringify({
  revision: await revision(),
  implementation: { file: go, copy: source(go) },
  baseline: proof("experiments/baseline/baseline_test.go", "TestF01ForcedRaceIssuesTwoReceipts"),
  protected: proof("internal/httpapi/claims_test.go", "TestF02OneWinnerPerRace"),
}, null, 2) + "\n");
console.log("recordings and excerpts copied");
