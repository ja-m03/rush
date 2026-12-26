// What somebody gets who clones the repository: exactly the files that git would
// keep, in a folder of their own, and then the README followed word for word.
import { existsSync, mkdirSync, readdirSync, readFileSync, rmSync } from "node:fs";
import { spawn } from "node:child_process";
import { join } from "node:path";
import { expect, freePort, get, root, run, secret, sleep, tools } from "./lib.mjs";

/**
 * Git decides which files these are, in an index of its own that is thrown away.
 * Nothing is committed and this folder does not become a repository.
 */
export async function freshCheckout() {
  const dir = join(root, ".data", "disposable", `fresh-${secret().slice(0, 8)}`), to = join(dir, "rush");
  mkdirSync(to, { recursive: true });
  const git = (...args) => run("git", ["-c", "core.autocrlf=false", "-c", "core.safecrlf=false", ...args], { capture: true, env: { GIT_DIR: join(dir, "index-only"), GIT_WORK_TREE: root } });
  await git("init", "-q");
  await git("add", "-A", ".");
  const files = (await git("ls-files", "-z")).stdout.split("\0").filter(Boolean);
  await git("checkout-index", "-a", `--prefix=${to.replaceAll("\\", "/")}/`);
  rmSync(join(dir, "index-only"), { recursive: true, force: true, maxRetries: 10 });
  const private_ = files.filter((f) => /^(rush-brief|\.data|\.tools|bin|dist|web\/(out|\.next|public\/recordings|test-results|node_modules))\/|(^|\/)\.env(\.(?!example)|$)|\.(log|pid|pem|key)$/.test(f));
  return { dir, to, files, private: private_, remove: () => rmSync(dir, { recursive: true, force: true, maxRetries: 30, retryDelay: 100 }) };
}

/** Runs the commands of the README there. Ports are others, so that a running stack is left alone. */
export async function followReadme({ to }) {
  const ports = {};
  for (const p of ["PG", "API", "PROVIDER", "WORKER", "HARNESS", "REDIS"]) ports[`RUSH_${p}_PORT`] = String(await freePort());
  // The toolchain is the one download that is not repeated: 500 MB with checksums. npm takes its packages from its cache if it has them.
  const env = { ...ports, RUSH_TOOLS: tools, npm_config_prefer_offline: "true" };
  const readme = readFileSync(join(to, "README.md"), "utf8"), seconds = {};
  const rush = async (...args) => {
    expect(readme.includes(`rush.mjs ${args[0]}`) || new RegExp(`\`${args[0]}\\b`).test(readme), `the README does not mention ${args[0]}`);
    const started = performance.now(), { stdout } = await run(process.execPath, [join("scripts", "rush.mjs"), ...args], { cwd: to, env, capture: true });
    seconds[args.join(" ")] = Math.round((performance.now() - started) / 100) / 10;
    return stdout;
  };
  const said = {}, origin = `http://127.0.0.1:${ports.RUSH_API_PORT}`;
  try {
    said.bootstrap = (await rush("bootstrap")).trim().split("\n").length + " tools ready";
    await rush("doctor");
    said.demo = /RUSH is running at (\S+)/.exec(await rush("demo"))?.[1];
    expect(said.demo?.startsWith(origin), `demo said ${said.demo}`);
    const page = await get(`${origin}/`), ready = await get(`${origin}/health/ready`);
    expect(page.status === 200 && String(page.body).includes("RUSH") && ready.status === 200, `page ${page.status}, ready ${ready.status}`);
    const duel = await rush("duel");
    said.duel = duel.trim().split("\n").slice(-2);
    expect(/Without protection: 2 orders/.test(duel) && /With protection: +1 order /.test(duel), duel);
    said.verify = JSON.parse(await rush("verify", JSON.parse(readFileSync(join(to, ".data", "dev", "duel", "protected", "trace.json"), "utf8")).runId)).verdict;
    said.test = (await rush("test")).replace(/\x1b\[[0-9;]*m/g, "").match(/Tests .*/)?.[0].replace(/\s+/g, " ");
    await rush("down");
    expect(!(await get(`${origin}/health/live`).catch(() => null)), "it still answers after down");
    // The page alone, by the command that keeps running until it is stopped.
    const port = await freePort(), child = spawn(process.execPath, [join("scripts", "rush.mjs"), "replay", "--port", String(port)], { cwd: to, env: { ...process.env, ...env }, stdio: "ignore", windowsHide: true });
    try {
      let answer; for (let i = 0; i < 50 && !answer; i++) { await sleep(100); answer = await get(`http://127.0.0.1:${port}/`).catch(() => null); }
      expect(answer?.status === 200, "replay does not answer");
      said.replay = "answers without any service";
    } finally { child.kill(); }
  } finally { if (existsSync(join(to, ".data"))) await run(process.execPath, [join("scripts", "rush.mjs"), "down"], { cwd: to, env, capture: true, allow: [0, 1] }); }
  const left = readdirSync(to).filter((f) => [".git", "bin", ".env.local", ".data"].includes(f));
  return { said, seconds, made: left };
}
