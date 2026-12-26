// Prometheus and Grafana beside a running stack, without containers. They read the
// files in deploy/ and take their settings from compose.yaml, so there is one source
// for both ways. Nothing a sale needs waits for them.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, openSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { portFree, root, run, sleep, tools as toolsDir, windows } from "./lib.mjs";

const { tools } = JSON.parse(readFileSync(join(root, "scripts", "toolchain.json"), "utf8"));
const pin = (name) => tools.find((t) => t.name === name);
const prometheusExe = join(toolsDir, pin("prometheus").probe), grafanaExe = join(toolsDir, pin("grafana").probe);
export const observeHere = () => windows && existsSync(prometheusExe) && existsSync(grafanaExe);

const service = (name) => new RegExp(`\\n  ${name}:\\n((?: {4}.*\\n|\\n)+)`).exec(readFileSync(join(root, "compose.yaml"), "utf8").replaceAll("\r\n", "\n"))[1];
/** What compose.yaml tells Prometheus, except where its files are. */
const flags = () => /command: \[(.*)\]/.exec(service("prometheus"))[1].split(", ").filter((f) => !/^--(config\.file|storage\.tsdb\.path)=/.test(f));
/** What compose.yaml tells Grafana, except addresses and folders. */
const settings = () => Object.fromEntries([...service("grafana").matchAll(/^ {6}(GF_\w+): "?([^"\n#]*?)"?(?: #.*)?$/gm)].map((m) => [m[1], m[2]]));

/** Prometheus' file for a stack whose programs listen somewhere else. */
export function configFor(stack) {
  const ports = { api: stack.apiPort, worker: stack.workerPort, provider: stack.providerPort };
  let n = 0;
  const text = readFileSync(join(root, "deploy", "prometheus", "prometheus.yml"), "utf8").replace(/targets: \["127\.0\.0\.1:\d+"\], labels: \{ program: (\w+) \}/g, (_, p) => { n++; return `targets: ["127.0.0.1:${ports[p]}"], labels: { program: ${p} }`; });
  if (n !== 3) throw new Error(`expected three programs in prometheus.yml, found ${n}`);
  return text.replace("rule_files: [rules.yml]", `rule_files: [${JSON.stringify(join(root, "deploy", "prometheus", "rules.yml"))}]`);
}

const place = (stack) => join(stack.dir, "observe");
const pidFile = (stack, name) => join(place(stack), `${name}.pid`);

/** Only a process that still is the program we started may be ended: numbers are used again. */
async function ours(pid, file) {
  const { stdout } = await run("powershell.exe", ["-NoProfile", "-NonInteractive", "-Command", `(Get-Process -Id ${Number(pid)} -ErrorAction SilentlyContinue).Path`], { capture: true, allow: [0, 1] });
  return stdout.trim() !== "" && resolve(stdout.trim()).toLowerCase() === resolve(file).toLowerCase();
}

async function launch(stack, name, file, args, env, ready) {
  const log = openSync(join(place(stack), `${name}.log`), "w");
  const child = spawn(file, args, { cwd: place(stack), detached: true, windowsHide: true, stdio: ["ignore", log, log], env: { ...process.env, ...env } });
  child.unref();
  writeFileSync(pidFile(stack, name), String(child.pid));
  for (const end = Date.now() + 90_000; Date.now() < end; await sleep(200)) {
    if (child.exitCode !== null) throw new Error(`${name} exited with ${child.exitCode}, see ${join(place(stack), `${name}.log`)}`);
    if (await fetch(ready, { signal: AbortSignal.timeout(1500) }).then((r) => r.ok, () => false)) return;
  }
  throw new Error(`${name} did not become ready, see ${join(place(stack), `${name}.log`)}`);
}

export async function startObservers(stack, { prometheusPort = Number(process.env.RUSH_PROMETHEUS_PORT ?? 9090), grafanaPort = Number(process.env.RUSH_GRAFANA_PORT ?? 3000) } = {}) {
  if (!observeHere()) throw new Error("Prometheus and Grafana are not here. Fetch them (600 MB) with: rush bootstrap --observe, or use --docker");
  await stopObservers(stack);
  for (const port of [prometheusPort, grafanaPort]) if (!(await portFree(port))) throw new Error(`port ${port} is taken by another program, set RUSH_PROMETHEUS_PORT or RUSH_GRAFANA_PORT`);
  const dir = place(stack), prometheus = `http://127.0.0.1:${prometheusPort}`, grafana = `http://127.0.0.1:${grafanaPort}`;
  rmSync(dir, { recursive: true, force: true }); // as with the containers, nothing is kept
  mkdirSync(join(dir, "plugins"), { recursive: true });
  writeFileSync(join(dir, "prometheus.yml"), configFor(stack));
  await Promise.all([
    launch(stack, "prometheus", prometheusExe, [`--config.file=${join(dir, "prometheus.yml")}`, `--storage.tsdb.path=${join(dir, "prometheus")}`, `--web.listen-address=127.0.0.1:${prometheusPort}`, ...flags()], {}, `${prometheus}/-/ready`),
    launch(stack, "grafana", grafanaExe, ["server", "--homepath", resolve(grafanaExe, "..", "..")], {
      ...settings(), RUSH_PROMETHEUS_URL: prometheus, RUSH_PAGE_URL: stack.origin, RUSH_DASHBOARDS: join(root, "deploy", "grafana", "dashboards"),
      GF_DASHBOARDS_DEFAULT_HOME_DASHBOARD_PATH: join(root, "deploy", "grafana", "dashboards", "rush.json"),
      GF_SERVER_HTTP_ADDR: "127.0.0.1", GF_SERVER_HTTP_PORT: String(grafanaPort),
      GF_PATHS_DATA: join(dir, "grafana"), GF_PATHS_LOGS: join(dir, "grafana"), GF_PATHS_PLUGINS: join(dir, "plugins"), GF_PATHS_PROVISIONING: join(root, "deploy", "grafana", "provisioning"),
    }, `${grafana}/api/health`),
  ]).catch(async (e) => { await stopObservers(stack); throw e; });
  return { prometheus, grafana };
}

/** What the two say about the files they were given, asked the way a person's browser would. */
export async function askObservers({ prometheus, grafana }) {
  const json = async (url, options) => { const r = await fetch(url, { signal: AbortSignal.timeout(15_000), ...options }); if (!r.ok) throw new Error(`${url}: ${r.status} ${(await r.text()).slice(0, 300)}`); return r.json(); };
  const targets = (await json(`${prometheus}/api/v1/targets`)).data.activeTargets.map((t) => ({ program: t.labels.program, health: t.health, error: t.lastError }));
  const alerts = Object.fromEntries((await json(`${prometheus}/api/v1/rules`)).data.groups.flatMap((g) => g.rules).map((r) => [r.name, r.health === "ok" ? r.state : `broken: ${r.lastError}`]));
  const { dashboard, meta } = await json(`${grafana}/api/dashboards/uid/rush`), panels = [];
  for (const p of dashboard.panels) for (const t of p.targets) {
    const { results } = await json(`${grafana}/api/ds/query`, { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ from: "now-5m", to: "now", queries: [{ ...t, intervalMs: 5000, maxDataPoints: 200 }] }) });
    const { error, frames = [] } = results[t.refId];
    panels.push({ panel: p.title, query: t.refId, error, series: frames.filter((f) => f.schema.name !== "exemplar" && f.data.values[0]?.length).length,
      latest: frames.filter((f) => f.schema.name !== "exemplar").map((f) => f.data.values[1]?.at(-1)),
      traces: frames.filter((f) => f.schema.name === "exemplar").flatMap((f) => f.data.values[f.schema.fields.findIndex((x) => x.name === "trace")] ?? []) });
  }
  return { targets, alerts, panels, mayChange: meta.canSave || meta.canEdit };
}

/** The alerts against made-up numbers, just below and just above each limit. */
export async function testAlerts() {
  const { stdout, stderr } = await run(join(prometheusExe, "..", "promtool.exe"), ["test", "rules", "rules.test.yml"], { cwd: join(root, "deploy", "prometheus"), capture: true });
  if (!/SUCCESS/.test(stdout + stderr)) throw new Error(stdout + stderr);
  return "SUCCESS";
}

export async function stopObservers(stack) {
  const did = {};
  for (const [name, file] of [["grafana", grafanaExe], ["prometheus", prometheusExe]]) {
    did[name] = "not running";
    if (!existsSync(pidFile(stack, name))) continue;
    const pid = readFileSync(pidFile(stack, name), "utf8").trim();
    if (await ours(pid, file)) {
      await run("taskkill.exe", ["/PID", pid, "/T", "/F"], { capture: true }); // with the plugins it has started
      for (let i = 0; i < 50 && (await ours(pid, file)); i++) await sleep(100);
      did[name] = "stopped, nothing kept";
    }
    rmSync(pidFile(stack, name), { force: true });
  }
  return did;
}
