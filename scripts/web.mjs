import { appendFileSync, cpSync, existsSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { Instance, programs } from "./instance.mjs";
import { exe, root, run, tools } from "./lib.mjs";
import { replay } from "./replay.mjs";

const web = join(root, "web");
const script = (path, args, options) => run(process.execPath, [join(web, "node_modules", ...path), ...args], { cwd: web, ...options });

/** The page's packages, and what it is made from beside its own code. */
export async function prepareWeb({ without = "" } = {}) {
  if (!existsSync(join(web, "node_modules", "next"))) {
    // npm is a script on Windows, so go through its JavaScript entry point.
    const npm = join(process.execPath, "..", ...(process.platform === "win32" ? [] : ["..", "lib"]), "node_modules", "npm", "bin", "npm-cli.js");
    await run(process.execPath, [npm, "ci", "--no-audit", "--no-fund"], { cwd: web });
  }
  await run(process.execPath, [join(web, "scripts", "copy-recordings.mjs")], { cwd: web, env: { RUSH_WITHOUT: without } });
}

/** base puts the page below a subpath, without leaves the largest recording out. */
export async function buildWeb({ base = "", without = "" } = {}) {
  await prepareWeb({ without });
  await script(["next", "dist", "bin", "next"], ["build"], { env: { NEXT_TELEMETRY_DISABLED: "1", RUSH_BASE_PATH: base } });
}

/** A recorded page as somebody else would host it: its own folder, its own path, nothing beside it. */
export async function hostedPage(dir, { base = "", without = "", grep, shots } = {}) {
  await buildWeb({ base, without });
  rmSync(dir, { recursive: true, force: true });
  cpSync(join(web, "out"), dir, { recursive: true });
  const server = await replay(0, { site: dir, base });
  try {
    const { stdout } = await playwright("recording", { RUSH_REPLAY_URL: `http://127.0.0.1:${server.address().port}${base}/`, ...(shots ? { RUSH_SHOTS: shots } : {}) }, true, ...(grep ? ["--grep", grep] : []));
    return { result: stdout.match(/\d+ passed.*/g), files: readdirSync(dir, { recursive: true }).length };
  } finally { server.close(); }
}

const playwright = (project, env, capture, ...files) => script(["@playwright", "test", "cli.js"], ["test", ...files, "--project", project], { env, capture });

/** One recorded section, "recovery" or "line", in a browser, from the static page alone. */
export async function recordedPage(project) {
  await buildWeb();
  const server = await replay(0);
  try {
    const { stdout } = await playwright(project, { RUSH_REPLAY_URL: `http://127.0.0.1:${server.address().port}`, RUSH_SHOTS: join(root, "docs", "images") }, true);
    return stdout.match(/\d+ passed.*/g);
  } finally { server.close(); }
}

/** Named tests of the recorded page, from what was built last. */
export async function recordedChecks(grep) {
  const server = await replay(0);
  try {
    const { stdout } = await playwright("recording", { RUSH_REPLAY_URL: `http://127.0.0.1:${server.address().port}` }, true, "--grep", grep);
    return stdout.match(/\d+ passed.*/g);
  } finally { server.close(); }
}

/** Playwright's Firefox does not start from AppData when the terminal belongs to a packaged app. A copy in .tools does. */
const firefox = join(tools, "browsers", "firefox", exe("firefox"));

/** A packed page, delivered by the very file that travels with it. */
export async function sitePage({ dir, base }, grep) {
  const { serve } = await import(pathToFileURL(join(dir, "serve.mjs")).href);
  const server = await serve(0, { site: join(dir, "site"), base });
  try {
    const { stdout } = await playwright("site", { RUSH_REPLAY_URL: `http://127.0.0.1:${server.address().port}${base}/` }, true, ...(grep ? ["--grep", grep] : []));
    return stdout.match(/\d+ passed.*/g);
  } finally { server.close(); }
}

/** The review of P17 on a finished page, in one engine. */
export async function designPage(project, { site, grep } = {}) {
  const server = await replay(0, site ? { site } : {});
  try {
    const { stdout } = await playwright(project, { RUSH_REPLAY_URL: `http://127.0.0.1:${server.address().port}`, ...(existsSync(firefox) ? { RUSH_FIREFOX: firefox } : {}) }, true, "--workers", "2", ...(grep ? ["--grep", grep] : []));
    return { result: stdout.match(/\d+ (passed|skipped).*/g), engine: project.replace("design-", "").replace("design", "chromium") };
  } finally { server.close(); }
}

/** The finished page, made worse in one way at a time. A review that likes these as well is worth nothing. */
const worse = [
  { name: "the focus cannot be seen", css: ":focus-visible{outline:none!important}", grep: "the focus can be seen", says: /ring/ },
  { name: "a bar covers what has the focus", css: ".masthead{position:fixed!important;inset:0 0 auto 0;height:320px!important;z-index:9;background:#101315}", grep: "the focus can be seen", says: /free/ },
  { name: "the page jumps while it loads", css: ".headline{animation:jump .4s steps(1)}@keyframes jump{0%{margin-top:240px}}", grep: "everything fits at 390", says: /nothing moves/ },
  { name: "buttons too small for a finger", css: ".tool{height:18px!important;min-height:0!important}", grep: "everything fits at 390", says: /small/ },
  { name: "the arrow of a list lies on its words", css: ".room-tools .room-row select{padding-right:8px!important}", grep: "everything fits at 390", says: /under/ },
  { name: "text that is hard to read", css: ".legend{color:#50585b!important}", grep: "everything fits at 1440", says: /color-contrast/ },
  { name: "no way to the sections on a phone", css: ".masthead nav button{display:none!important}", grep: "two touches away", says: /Sections/ },
  { name: "a button that does nothing", js: "addEventListener('click',function(e){if(e.target.closest('[aria-label=\"Zoom in\"]'))e.stopImmediatePropagation()},true)", grep: "no button is dead", says: /Zoom in/ },
  { name: "seats that differ by nothing in a high-contrast theme", css: "@media (forced-colors:active){.seat-cell{forced-color-adjust:auto!important}}", grep: "high-contrast", says: /each state looks different/ },
];
export async function designSabotage() {
  const next = worse.entries(), results = [], base = join(root, ".data", "worse");
  const one = async ([i, w]) => {
    const site = join(base, String(i)), started = performance.now();
    cpSync(join(web, "out"), site, { recursive: true });
    if (w.css) for (const f of readdirSync(join(site, "_next", "static", "chunks")).filter((x) => x.endsWith(".css"))) appendFileSync(join(site, "_next", "static", "chunks", f), w.css);
    if (w.js) { const page = join(site, "index.html"); writeFileSync(page, readFileSync(page, "utf8").replace("<head>", () => `<head><script>${w.js}</script>`)); }
    let said = "";
    try { await designPage("design", { site, grep: w.grep }); } catch (e) { said = e.output ?? e.message; }
    results[i] = { sabotage: w.name, caught: w.says.test(said), ...(w.says.test(said) ? {} : { said: said.slice(0, 1500) }), seconds: Math.round((performance.now() - started) / 100) / 10 };
  };
  rmSync(base, { recursive: true, force: true });
  try { await Promise.all([0, 1].map(async () => { for (const w of next) await one(w); })); return results; } finally { rmSync(base, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 }); }
}

/** The crowd's button, in a browser, against any running stack that serves the page. */
export async function livePage(origin, file, env = {}) {
  const { stdout } = await playwright("live", { RUSH_LIVE_URL: origin, ...env }, true, file);
  return stdout.match(/\d+ passed.*/g);
}

/** The real Grafana beside a running stack, in a real browser. */
export async function dashboardPage(origin, grafana, env = {}) {
  const { stdout } = await playwright("dashboards", { RUSH_LIVE_URL: origin, RUSH_GRAFANA_URL: grafana, ...env }, true);
  return stdout.match(/\d+ passed.*/g);
}

export async function e2e({ capture = false, shots } = {}) {
  const dev = Instance.dev();
  const server = await replay(0);
  const output = [];
  try {
    const running = await Promise.all(programs.map((p) => dev.live(p)));
    if (running.includes(null)) throw new Error("the local services are not all running, start them with: rush demo");
    output.push((await playwright("live", { RUSH_LIVE_URL: dev.origin, RUSH_PROVIDER_URL: dev.providerOrigin }, capture)).stdout);
    await dev.stopAll(); // the static page has to work alone
    output.push((await playwright("replay", { RUSH_REPLAY_URL: `http://127.0.0.1:${server.address().port}`, RUSH_LIVE_URL: dev.origin,
      ...(shots ? { RUSH_SHOTS: shots } : {}) }, capture)).stdout);
    return output;
  } finally {
    server.close();
    await dev.startAll();
  }
}
