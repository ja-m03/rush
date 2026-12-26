import { spawn } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, readdirSync, statSync, writeFileSync } from "node:fs";
import { connect, createServer } from "node:net";
import { cpus, platform, release, totalmem } from "node:os";
import { basename, dirname, join, relative, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";

export const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
export const windows = process.platform === "win32";
export const exe = (name) => (windows ? `${name}.exe` : name);
export const bin = (name) => join(root, "bin", exe(name));
export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

/** RUSH_TOOLS points several checkouts at one toolchain. */
export const tools = process.env.RUSH_TOOLS || join(root, ".tools");
const portable = existsSync(join(tools, "go", "bin", exe("go")));
export const goExe = portable ? join(tools, "go", "bin", exe("go")) : "go";
export const pgExe = (name) =>
  existsSync(join(tools, "pgsql", "bin", exe(name))) ? join(tools, "pgsql", "bin", exe(name)) : exe(name);
/** Redis is optional everywhere except in the gate that tests it. */
export const redisExe = (() => {
  const found = existsSync(tools) ? readdirSync(tools).filter((d) => /^Redis-/.test(d)).map((d) => join(tools, d, exe("redis-server"))).find(existsSync) : null;
  return found ?? process.env.RUSH_REDIS_SERVER ?? null;
})();
/**
 * Docker, wherever it was installed. A terminal that was open before the install
 * does not have it on its PATH, and the client looks for its helpers there too.
 */
export const dockerEnv = (() => {
  if (!windows) return {};
  const found = [join(process.env.LOCALAPPDATA ?? "", "Programs", "DockerDesktop"), join(process.env.ProgramFiles ?? "", "Docker", "Docker")]
    .map((d) => join(d, "resources", "bin")).find((d) => existsSync(join(d, "docker.exe")));
  return found ? { PATH: `${process.env.PATH};${found}` } : {};
})();
export const gccDir = join(tools, "w64devkit", "bin");

export const goEnv = () =>
  portable
    ? {
        GOROOT: join(tools, "go"), GOPATH: join(tools, "gopath"), GOCACHE: join(tools, "gocache"),
        GOTOOLCHAIN: "local", GOFLAGS: "-modcacherw", GOTELEMETRY: "off", CGO_ENABLED: "0",
      }
    : { CGO_ENABLED: "0" };

export class CommandError extends Error {
  constructor(command, code, output) {
    super(`${command} exited with status ${code}`);
    this.code = code;
    this.output = output;
  }
}

/** Runs to completion. Rejects on a non-zero exit so failures propagate. */
export function run(command, args, { env = {}, cwd = root, capture = false, allow = [0] } = {}) {
  return new Promise((ok, fail) => {
    const child = spawn(command, args, {
      cwd, windowsHide: true, env: { ...process.env, ...env },
      stdio: capture ? ["ignore", "pipe", "pipe"] : ["ignore", "inherit", "inherit"],
    });
    let stdout = "", stderr = "";
    child.stdout?.on("data", (d) => (stdout += d));
    child.stderr?.on("data", (d) => (stderr += d));
    child.on("error", fail);
    child.on("close", (code) =>
      allow.includes(code) ? ok({ code, stdout, stderr })
        : fail(new CommandError(`${command.split(/[\\/]/).pop()} ${args.join(" ")}`, code, stdout + stderr)));
  });
}

export const secret = () => randomBytes(18).toString("hex");

export const freePort = () =>
  new Promise((ok, fail) => {
    const s = createServer();
    s.on("error", fail);
    s.listen(0, "127.0.0.1", () => { const { port } = s.address(); s.close(() => ok(port)); });
  });

/** Sends plain commands to a Redis server on this machine and resolves to the raw answer, or null. */
export const redis = (port, password, ...commands) =>
  new Promise((ok) => {
    let text = "";
    const s = connect(port, "127.0.0.1", () => s.write([`AUTH ${password}`, ...commands, "QUIT", ""].join("\r\n")));
    s.setTimeout(2000, () => s.destroy());
    s.on("data", (d) => (text += d));
    s.on("error", () => ok(null));
    s.on("close", () => ok(text || null));
  });

export const portFree = (port) =>
  new Promise((ok) => {
    const s = createServer();
    s.on("error", () => ok(false));
    s.listen(port, "127.0.0.1", () => s.close(() => ok(true)));
  });

// What the Go programs are built from. The viewer is versioned separately, so
// restyling a page does not make a recorded run look stale.
const sourceRoots = ["cmd", "internal", "db", "experiments", "contracts", "go.mod", "go.sum"];

function* walk(path) {
  if (!existsSync(path)) return;
  if (statSync(path).isFile()) { yield path; return; }
  for (const name of readdirSync(path).sort()) yield* walk(join(path, name));
}

/**
 * Names what the Go programs are built from by its content. The name stays the
 * same when the work is committed or cloned, so a recording that is stored beside
 * its source still fits it. The commit is told separately, where there is one.
 */
export async function revision() {
  const hash = createHash("sha256");
  for (const start of sourceRoots)
    for (const file of walk(join(root, start))) {
      hash.update(relative(root, file).split(sep).join("/") + "\0");
      hash.update(readFileSync(file));
    }
  return `worktree-${hash.digest("hex").slice(0, 12)}`;
}

/** The commit of a git checkout and whether anything was changed since, or null. */
export async function commit() {
  if (!existsSync(join(root, ".git"))) return null;
  try {
    const [head, status] = await Promise.all([["rev-parse", "HEAD"], ["status", "--porcelain"]].map((a) => run("git", a, { capture: true })));
    return { id: head.stdout.trim(), changed: Boolean(status.stdout.trim()) };
  } catch { return null; } // no commit yet
}

export async function build() {
  const rev = await revision();
  mkdirSync(join(root, "bin"), { recursive: true });
  const dirs = ["cmd", "experiments"].flatMap((d) => (existsSync(join(root, d)) ? [`./${d}/...`] : []));
  await run(goExe, ["build", "-trimpath", "-ldflags", `-X rush/internal/build.Revision=${rev}`, "-o", `bin${sep}`, ...dirs],
    { env: goEnv() });
  return rev;
}

/** The worker with pause points for tests. It gets its own name and never replaces the normal one. */
export async function buildCrashWorker() {
  await run(goExe, ["build", "-trimpath", "-tags", "crashtest", "-ldflags", `-X rush/internal/build.Revision=${await revision()}`,
    "-o", join("bin", exe("worker-crashtest")), "./cmd/worker"], { env: goEnv() });
}

export const machine = () => ({
  os: `${platform()} ${release()}`, cpu: cpus()[0].model.trim(), logicalCpus: cpus().length,
  memoryGiB: Math.round(totalmem() / 2 ** 30), node: process.version,
});

/** Runs named steps in order, times each one and writes the outcome, pass or fail. */
export async function gate(name, evidenceFile, body) {
  const steps = [];
  const facts = {};
  const started = new Date();
  const step = async (label, fn) => {
    const t = performance.now();
    try {
      const detail = await fn();
      const ms = Math.round(performance.now() - t);
      steps.push({ label, ok: true, ms, ...(detail === undefined ? {} : { detail }) });
      console.log(`  pass  ${String(ms).padStart(6)} ms  ${label}`);
      return detail;
    } catch (error) {
      const ms = Math.round(performance.now() - t);
      steps.push({ label, ok: false, ms, error: error.message });
      if (error.output) {
        const log = join(root, ".data", "logs", `${basename(evidenceFile, ".json")}-failed.log`);
        mkdirSync(dirname(log), { recursive: true });
        writeFileSync(log, error.output);
      }
      console.log(`  FAIL  ${String(ms).padStart(6)} ms  ${label}\n        ${error.message}\n${error.output ?? ""}`);
      throw error;
    }
  };
  console.log(name);
  let ok = false;
  try { await body(step, facts); ok = true; } catch { /* recorded above */ }
  const report = {
    gate: name, source: "measured", verdict: ok ? "passed" : "failed",
    startedAt: started.toISOString(), elapsedMs: Date.now() - started.getTime(),
    revision: await revision(), commit: await commit() ?? undefined, machine: machine(), ...facts, steps,
  };
  mkdirSync(dirname(evidenceFile), { recursive: true });
  // Error messages name whole paths, and those name whoever works on this computer.
  const here = JSON.stringify(root + sep).slice(1, -1);
  writeFileSync(evidenceFile, JSON.stringify(report, null, 2).replaceAll(here, "").replaceAll(root.replaceAll("\\", "/") + "/", "") + "\n");
  console.log(`${report.verdict} in ${(report.elapsedMs / 1000).toFixed(1)} s, recorded in ${relative(root, evidenceFile)}`);
  return ok;
}

export const expect = (condition, message) => { if (!condition) throw new Error(message); };

export async function get(url, options = {}) {
  const response = await fetch(url, { ...options, signal: AbortSignal.timeout(options.timeout ?? 5000) });
  const text = await response.text();
  let body = text;
  try { body = JSON.parse(text); } catch { /* not JSON */ }
  return { status: response.status, headers: response.headers, body };
}
