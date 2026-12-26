import { cpSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createHash } from "node:crypto";
import { join, relative, sep } from "node:path";
import { audience } from "../audience.mjs";
import { scenario } from "../client.mjs";
import { Instance } from "../instance.mjs";
import { integration } from "../integration.mjs";
import { bin, build, expect, gate, get, pgExe, revision, root, run } from "../lib.mjs";
import { mutate } from "../mutate.mjs";
import { recordCrowd, recordDrill, recordProtected } from "../record.mjs";
import { buildWeb, hostedPage, recordedPage } from "../web.mjs";

const recordings = join(root, "evidence", "recordings"), web = join(root, "web");
const folders = (dir) => readdirSync(dir, { withFileTypes: true }).filter((e) => e.isDirectory()).flatMap((e) => (e.name === "drills" ? folders(join(dir, e.name)) : [join(dir, e.name)]));
const nameOf = (dir) => relative(recordings, dir).split(sep).join("/");
const check = async (...dirs) => { const r = await run(bin("export"), ["check", ...dirs], { capture: true, allow: [0, 2] }); return { code: r.code, results: JSON.parse(`[${r.stdout.trim().replace(/\n\}\n\{/g, "\n},\n{")}]`) }; };
const vitest = async (files, env = {}) => (await run(process.execPath, [join(web, "node_modules", "vitest", "vitest.mjs"), "run", ...files], { cwd: web, capture: true, env: { NO_COLOR: "1", ...env } })).stdout.match(/Tests .*/)[0].replace(/\s+/g, " ");

/** What the booking tables say about every seat, read without any of the project's Go or page code. */
async function booked(stack, runId, file) {
  const { stdout } = await run(pgExe("psql"), ["-XAtqc", `SELECT json_build_object('runId', '${runId}', 'seats', json_agg(json_build_object('seatId', s.seat_id, 'state', s.state, 'version', s.version, 'holdId', r.reservation_id, 'buyer', b.alias) ORDER BY s.seat_id COLLATE "C"))
    FROM seats s LEFT JOIN reservations r ON r.run_id = s.run_id AND r.seat_id = s.seat_id AND r.state IN ('HELD', 'PAYMENT_PENDING', 'CONFIRMED') LEFT JOIN buyers b ON b.run_id = r.run_id AND b.buyer_id = r.buyer_id WHERE s.run_id = '${runId}'`, stack.toolEnv().RUSH_VERIFY_DATABASE_URL], { capture: true });
  writeFileSync(file, stdout);
  return JSON.parse(stdout);
}

/** F20 from the outside: every kind of recording, cut off or with another order, also with new digests. */
async function tampered(dir) {
  const cases = { "audience-smoke": ["stream/000.json", "trace.json", "seats/C.json"], "duel-baseline": ["trace.json"], "duel-protected": ["trace.json"], "waiting-room": ["trace.json"], "drills/lost-reply": ["trace.json"] }, seen = {};
  for (const [name, files] of Object.entries(cases))
    for (const file of files)
      for (const [how, change] of [["cut off", (t) => t.slice(0, Math.floor(t.length * 0.9))], ["another order number", (t) => t.replace(/ord_\w{16}/, `ord_${"z".repeat(16)}`)]])
        for (const hidden of [false, true]) {
          const copy = join(dir, "tampered"), path = join(copy, ...file.split("/"));
          rmSync(copy, { recursive: true, force: true });
          cpSync(join(recordings, ...name.split("/")), copy, { recursive: true });
          const before = readFileSync(path, "utf8"), after = change(before);
          if (after === before) continue; // no order number is in this file
          writeFileSync(path, after);
          if (hidden) {
            const index = JSON.parse(readFileSync(join(copy, "recording.json"), "utf8")), entry = index.files.find((f) => f.path === file);
            Object.assign(entry, { bytes: Buffer.byteLength(after), sha256: createHash("sha256").update(after).digest("hex") });
            writeFileSync(join(copy, "recording.json"), JSON.stringify(index));
          }
          const { code, results: [r] } = await check(copy), failed = r.checks.filter((c) => !c.ok);
          expect(code === 2 && r.verdict === "DAMAGED" && failed.length, `${name}, ${file} ${how}: ${JSON.stringify(r)}`);
          seen[`${name}, ${file} ${how}${hidden ? ", with new digests" : ""}`] = failed.map((c) => c.id).join();
        }
  return seen;
}

export default async function p13() {
  let stack;
  try {
    return await gate("P13 recordings anybody can inspect", join(root, "evidence", "gates", "p13.json"), async (step) => {
      stack = await Instance.disposable("p13", {}, { cache: true });
      const out = join(stack.dir, "recordings");
      await step("build, and start an empty stack", async () => {
        await Promise.all([build(), stack.startPostgres()]);
        await stack.migrate();
        await stack.startAll();
      });
      await step("every recording on the page is valid, without a database, and from this source", async () => {
        const dirs = folders(recordings), { code, results } = await check(...dirs), now = await revision();
        expect(code === 0 && results.length === 12 && results.every((r) => r.verdict === "VALID"), JSON.stringify(results.filter((r) => r.verdict !== "VALID"), null, 2));
        const from = dirs.map((d) => JSON.parse(readFileSync(join(d, "recording.json"), "utf8")));
        const old = from.filter((x) => x.revision !== now).map((x) => x.name);
        expect(!old.length, `recorded by other source than ${now}: ${old}`);
        return from.map((x, i) => ({ name: nameOf(dirs[i]), run: x.runId, shows: x.verdict, files: x.files.length, bytes: x.files.reduce((n, f) => n + f.bytes, 0), changes: Number(x.stream?.cursor ?? 0), parts: x.stream?.chunks.length ?? 0 }));
      });
      let crowd;
      await step("a crowd, a race and an experiment are exported from a new sale", async () => {
        crowd = await recordCrowd(stack, join(out, "crowd"));
        const duel = await recordProtected(stack, join(out, "duel")), drill = await recordDrill(stack, "late-approval", join(out, "drill"));
        // The experiment again, and a race as the page starts one, read from the databases by their numbers alone.
        const { trace: live } = await scenario(stack.origin, "duel");
        for (const id of [live.runId, drill.run]) await run(bin("export"), ["run", id, "-out", join(out, id)], { env: stack.toolEnv(), capture: true });
        const { code, results } = await check(...folders(out));
        expect(code === 0 && results.length === 5, JSON.stringify(results, null, 2));
        return { crowd: crowd.run, stream: crowd.stream, duel: duel.runId, liveDuel: live.runId, drill: drill.run };
      });
      await step("refused: an older one in its place, another verdict, a stopped crowd as complete, a run that never was", async () => {
        const ask = async (...args) => { const r = await run(bin("export"), ["run", ...args], { env: stack.toolEnv(), capture: true, allow: [0, 2] }); expect(r.code === 2, `exported: ${args}`); return r.stderr.trim(); };
        const flag = join(stack.dir, "stop"), timer = setTimeout(() => writeFileSync(flag, ""), 1500);
        const stopped = await audience(stack, "smoke", { dir: join(stack.dir, "audience", "stopped"), stopFile: flag }).finally(() => clearTimeout(timer));
        const said = [await ask(crowd.run, "-out", join(out, "crowd"), "-journal", join(stack.dir, "audience", "smoke", "journal.json")), await ask(crowd.run, "-out", join(out, "x"), "-expect", "OVERSOLD", "-journal", join(stack.dir, "audience", "smoke", "journal.json")),
          await ask(stopped.journal.runId, "-out", join(out, "x"), "-journal", join(stopped.dir, "journal.json")), await ask("run_aaaaaaaaaaaaaaaa", "-out", join(out, "x"))];
        expect(!readdirSync(out).includes("x") && !readdirSync(out).some((f) => f.endsWith(".draft")), "something was left behind");
        return said;
      });
      await step("the page's own playback of the new sale ends with what its database has", async () => {
        const file = join(stack.dir, "booked.json"), rows = await booked(stack, crowd.run, file), { body } = await get(`${stack.origin}/v1/runs/${crowd.run}`);
        expect(rows.seats.length === 80 && rows.seats.filter((s) => s.state === "CONFIRMED").length === body.confirmed, JSON.stringify(body));
        await buildWeb();
        const result = await vitest(["tests/recording.test.ts", "-t", "the end of the playback"], { RUSH_EXPORTED: join(out, "crowd"), RUSH_BOOKED: file });
        expect(/ 1 passed/.test(result), result);
        return { run: crowd.run, seats: rows.seats.length, sold: body.confirmed, changes: crowd.stream.changes, digest: crowd.stream.digest };
      });
      await step("F20: files cut off, or with another order number, are refused in every kind of recording", () => tampered(stack.dir));
      await step("unit tests: random moments, every step of the race, damaged files, addresses", () => vitest(["tests/recording.test.ts", "tests/stream.test.ts", "tests/room.test.ts", "tests/contract.test.ts"]));
      await stack.stopAll(); // from here on there is no service
      await stack.stopPostgres();
      const hosted = join(stack.dir, "hosted");
      await step("browser: below a subpath, no service and no other host. Links, reloads, speeds, pause, tour, damage, 1440 to 320 pixels", () => hostedPage(hosted, { base: "/work/rush", shots: join(root, "docs", "images") }));
      await step("browser: the tour of a page built without the largest recording", () => hostedPage(hosted, { without: "audience-show", grep: "the tour|any moment" }));
      await step("browser: the usual page, built last, still works", () => recordedPage("recovery"));
      await step("Go tests on real PostgreSQL with the race detector", async () => {
        const { raceDetector, output } = await integration({ verbose: true, capture: true, packages: ["httpapi", "verify", "recording"].map((p) => `./internal/${p}`) });
        const logs = join(Instance.test().dir, "logs"), tests = ["TestF20RecordingIsCheckedWithoutADatabase"];
        mkdirSync(logs, { recursive: true });
        writeFileSync(join(logs, "p13.log"), output);
        for (const name of tests) expect(output.includes(`--- PASS: ${name} `), `${name} did not run`);
        return { raceDetector, tests };
      });
      await step("seven sabotaged versions are each caught", async () => {
        const results = await mutate("p13");
        expect(results.length === 7 && results.every((r) => r.caught), JSON.stringify(results, null, 2));
        return results;
      });
    });
  } finally { await stack?.destroy(); }
}
