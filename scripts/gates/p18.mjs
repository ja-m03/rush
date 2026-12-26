import { createHash } from "node:crypto";
import { appendFileSync, cpSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { parts } from "../ci.mjs";
import { followReadme, freshCheckout } from "../fresh.mjs";
import { localSecrets } from "../instance.mjs";
import { expect, gate, root, secret } from "../lib.mjs";
import { releaseCheck } from "../release.mjs";
import { dist, packSite } from "../site.mjs";
import { sitePage } from "../web.mjs";

const base = "/rush";
const edit = (file, change) => { const before = readFileSync(file, "utf8"), after = change(before); expect(after !== before, `nothing to change in ${file}`); writeFileSync(file, after); };
const digest = (raw) => ({ bytes: Buffer.byteLength(raw), sha256: createHash("sha256").update(raw).digest("hex") });

/** The packed page, spoiled in one way at a time. Each has to be refused by the rule that is there for it. */
const spoiled = [
  ["evidence that calls itself illustrative", /measured, whole/, (d) => edit(join(d, "recordings", "duel-baseline", "recording.json"), (t) => t.replace('"measured"', '"illustrative"'))],
  ["another order number, with a digest that fits", /measured, whole/, (d) => {
    const dir = join(d, "recordings", "duel-protected"), trace = join(dir, "trace.json");
    edit(trace, (t) => t.replace(/ord_\w{16}/, `ord_${"z".repeat(16)}`));
    edit(join(dir, "recording.json"), (t) => { const index = JSON.parse(t); Object.assign(index.files.find((f) => f.path === "trace.json"), digest(readFileSync(trace, "utf8"))); return JSON.stringify(index); });
  }],
  ["a recording by other source", /measured, whole/, (d) => edit(join(d, "recordings", "waiting-room", "recording.json"), (t) => t.replace(/worktree-\w{12}/, "worktree-000000000000"))],
  ["a part of a recording is missing", /measured, whole/, (d) => rmSync(join(d, "recordings", "audience-smoke", "stream", "000.json"))],
  ["a sample next to the recordings", /measured, whole/, (d) => cpSync(join(d, "recordings", "duel-baseline", "trace.json"), join(d, "recordings", "duel-baseline", "example.json"))],
  ["a program is missing", /every asset/, (d) => { const dir = join(d, "_next", "static", "chunks"), page = readFileSync(join(d, "index.html"), "utf8"); rmSync(join(dir, readdirSync(dir).find((f) => f.endsWith(".js") && page.includes(f)))); }],
  ["a font is missing", /every asset/, (d) => { const dir = join(d, "_next", "static", "media"); rmSync(join(dir, readdirSync(dir).find((f) => f.endsWith(".woff2")))); }],
  ["the styles are asked for beside the path", /every asset/, (d) => edit(join(d, "index.html"), (t) => t.replace(/href="\/rush(\/_next\/[^"]+\.css)/, 'href="$1'))],
  ["a link to nowhere", /every asset/, (d) => edit(join(d, "index.html"), (t) => t.replace("</main>", '<a href="/rush/results/">Results</a></main>'))],
  ["a link to a section that is not there", /every asset/, (d) => edit(join(d, "index.html"), (t) => t.replace("</main>", '<a href="#prices">Prices</a></main>'))],
  ["a program from another host", /every asset/, (d) => edit(join(d, "index.html"), (t) => t.replace("</head>", '<script src="https://cdn.example/x.js"></script></head>'))],
  ["the address of the local service", /on this computer/, (d) => { const dir = join(d, "_next", "static", "chunks"); appendFileSync(join(dir, readdirSync(dir).find((f) => f.endsWith(".js"))), '\n;var u="http://127.0.0.1:8090/v1/runs";'); }],
  ["a page that believes the local service delivers it", /on this computer/, (d) => edit(join(d, "index.html"), (t) => t.replace("<head>", "<head><script>window.__RUSH_LOCAL__=true</script>"))],
  ["a local password", /no secret/, (d) => appendFileSync(join(d, "recordings", "duel-baseline", "explanation.txt"), `\n${localSecrets().RUSH_APP_PASSWORD}`)],
  ["a control session", /no secret/, (d) => appendFileSync(join(d, "source", "commands.go.txt"), `\n// Cookie: rush_control=${secret()}`)],
  ["a line of a raw log", /no secret/, (d) => appendFileSync(join(d, "source", "commands.go.txt"), '\n{"time":"2026-12-25T10:00:00Z","level":"INFO","msg":"request"}')],
  ["the folder of whoever built it", /no secret/, (d) => appendFileSync(join(d, "source", "commands.go.txt"), "\n// C:\\Users\\somebody\\rush")],
  ["a whole log file", /belong to the page/, (d) => writeFileSync(join(d, "api.log"), "started\n")],
  ["a source map", /belong to the page/, (d) => writeFileSync(join(d, "_next", "static", "chunks", "a.js.map"), "{}")],
];
/** These two look like any other program. Only a browser notices. */
const calling = [["asks the local service, below the path", 'fetch("v1/runs").catch(function(){})'], ["asks the local service, beside the path", 'fetch("/local/scenarios",{method:"POST"}).catch(function(){})']];

export default () => gate("P18 a page for everybody, and the checks before it", join(root, "evidence", "gates", "p18.json"), async (step) => {
  await step("Go: form, mistakes and unit tests", parts.go);
  await step("page: types and unit tests, playing recordings back included", parts.web);
  await step("documents, workflows and the reports of every other gate", () => parts.evidence({ coming: ["evidence/gates/p18.json", "evidence/gates/p19.json"] }));
  let packed;
  await step("the finished page below a path, and the guard lets it through", async () => {
    packed = await packSite({ base, dir: dist });
    expect(packed.rules.every((r) => r.ok), JSON.stringify(packed.rules.filter((r) => !r.ok), null, 2));
    return packed.rules.map((r) => `${r.rule}: ${r.found}`);
  });
  await step("browser: that page, delivered by the server that travels with it. Every link, a wrong address, nothing asked beside the path", () => sitePage(packed));
  await step(`${spoiled.length} spoiled pages are each refused, by the right rule`, async () => {
    const copy = join(root, ".data", "spoiled"), seen = {};
    try {
      for (const [what, rule, spoil] of spoiled) {
        rmSync(copy, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 });
        cpSync(packed.site, copy, { recursive: true });
        spoil(copy);
        const failed = (await releaseCheck(copy, { base })).filter((r) => !r.ok);
        expect(failed.some((r) => rule.test(r.rule)), `${what}: ${JSON.stringify(failed)}`);
        // What it said, without the value itself.
        seen[what] = failed.find((r) => rule.test(r.rule)).problems[0];
      }
      return seen;
    } finally { rmSync(copy, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 }); }
  });
  await step("two pages that quietly call the local service are caught in the browser", async () => {
    const dir = join(root, ".data", "spoiled"), seen = {};
    try {
      for (const [what, program] of calling) {
        rmSync(dir, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 });
        cpSync(packed.dir, dir, { recursive: true });
        edit(join(dir, "site", "index.html"), (t) => t.replace("</head>", `<script>${program}</script></head>`));
        let said = "";
        try { await sitePage({ dir, base }, "nothing is asked"); } catch (e) { said = e.output ?? e.message; }
        expect(/\+\s+"http:\/\/127\.0\.0\.1:\d+\/\S*(v1\/runs|local\/scenarios)"/.test(said), `${what}: not noticed. ${said.slice(0, 1500)}`);
        seen[what] = "noticed";
      }
      return seen;
    } finally { rmSync(dir, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 }); }
  });
  await step("all database tests on real PostgreSQL with the race detector", parts.database);
  await step("a small sale through every program, checked from outside, and the live page in a browser", parts.smoke);
  await step("a fresh checkout, by the README alone", async () => {
    const fresh = await freshCheckout();
    try {
      expect(!fresh.private.length, `git would keep ${fresh.private}`);
      expect(["README.md", ".github/workflows/check.yml", "web/package-lock.json", "go.sum", "scripts/serve.mjs"].every((f) => fresh.files.includes(f)), "a file is missing that belongs in it");
      return { files: fresh.files.length, ...(await followReadme(fresh)) };
    } finally { fresh.remove(); }
  });
});
