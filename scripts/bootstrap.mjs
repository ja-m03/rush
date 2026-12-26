// Fetches the pinned portable toolchain into .tools. Windows x64 only.
// No installer, no administrator rights, no PATH or registry changes.
import { spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { createReadStream, existsSync, mkdirSync, readFileSync, rmSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const tools = process.env.RUSH_TOOLS || join(root, ".tools");
const { tools: pins } = JSON.parse(readFileSync(join(root, "scripts", "toolchain.json"), "utf8"));

// System32 tar is bsdtar, which reads zip. Git's GNU tar does not.
const system = (exe) => join(process.env.SystemRoot ?? "C:\\Windows", "System32", exe);

const run = (cmd, args, cwd) =>
  new Promise((ok, fail) => {
    const child = spawn(cmd, args, { cwd, stdio: ["ignore", "ignore", "inherit"], windowsHide: true });
    child.on("error", fail);
    child.on("exit", (code) => (code === 0 ? ok() : fail(new Error(`${cmd} exited ${code}`))));
  });

const sha256 = (file) =>
  new Promise((ok, fail) => {
    const hash = createHash("sha256");
    createReadStream(file).on("data", (d) => hash.update(d)).on("error", fail).on("end", () => ok(hash.digest("hex")));
  });

async function install(pin) {
  if (existsSync(join(tools, pin.probe))) return `${pin.name} ${pin.version} already present`;
  const dir = join(tools, "downloads", pin.name);
  const archive = join(dir, pin.file);
  mkdirSync(dir, { recursive: true });
  const started = Date.now();
  if (!existsSync(archive)) {
    await run(system("curl.exe"), ["-fsSL", "--retry", "3", "-o", `${archive}.part`, pin.url]);
    const { renameSync } = await import("node:fs");
    renameSync(`${archive}.part`, archive);
  }
  const digest = await sha256(archive);
  if (pin.sha256 && digest !== pin.sha256) {
    rmSync(archive);
    throw new Error(`${pin.name}: checksum mismatch, expected ${pin.sha256}, got ${digest}`);
  }
  if (pin.selfExtracting) await run(archive, ["-y", `-o${tools}`], dir);
  else await run(system("tar.exe"), ["-xf", archive, "-C", tools, ...pin.extract], dir);
  if (!existsSync(join(tools, pin.probe))) throw new Error(`${pin.name}: ${pin.probe} missing after extraction`);
  rmSync(archive);
  const note = pin.sha256 ? "checksum verified" : "NO PINNED CHECKSUM";
  return `${pin.name} ${pin.version} ready in ${((Date.now() - started) / 1000).toFixed(1)}s, ${note}, sha256 ${digest}`;
}

if (process.platform !== "win32" || process.arch !== "x64") {
  console.error("bootstrap supports Windows x64. Elsewhere use Docker Compose, or put Go and PostgreSQL 18 on PATH.");
  process.exit(2);
}
// The dashboards are 600 MB that nobody needs for a sale, so they are fetched only when asked for.
const wanted = pins.filter((p) => !p.onlyWith || process.argv.includes(p.onlyWith));
const results = await Promise.allSettled(wanted.map(install));
for (const r of results) console.log(r.status === "fulfilled" ? `ok    ${r.value}` : `FAIL  ${r.reason.message}`);
process.exit(results.some((r) => r.status === "rejected") ? 1 : 0);
