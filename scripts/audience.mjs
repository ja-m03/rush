// Sends a simulated crowd and has another program check every single buyer.
import { mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";
import { bin, run } from "./lib.mjs";

/** One run: `sim` plays the buyers over HTTP, `verify` compares their journal with
 *  both databases. The two are separate processes and share only the journal. */
export async function audience(stack, preset, { dir, heavy = false, stopFile, flags = [] } = {}) {
  dir ??= join(stack.dir, "audience", preset);
  mkdirSync(dir, { recursive: true });
  for (const old of readdirSync(dir)) if (/^(journal|report)(-\d+)?\.json$/.test(old)) rmSync(join(dir, old));
  const args = ["-url", stack.origin, "-provider", stack.providerOrigin, "-preset", preset, "-out", dir, ...(heavy ? ["-heavy"] : []), ...(stopFile ? ["-stop-file", stopFile] : []), ...flags];
  const sent = await run(bin("sim"), args, { capture: true, allow: [0, 3] });
  const rounds = readdirSync(dir).filter((f) => /^journal(-\d+)?\.json$/.test(f)).sort();
  const runs = await Promise.all(rounds.map((f) => checked(stack, join(dir, f))));
  return { dir, code: sent.code, text: sent.stdout, runs, ...runs.at(-1) };
}

export async function checked(stack, path) {
  const journal = JSON.parse(readFileSync(path, "utf8"));
  const { code, stdout, stderr } = await run(bin("verify"), ["audience", path], { env: stack.toolEnv(), capture: true, allow: [0, 1, 2] });
  if (!stdout.trim()) throw new Error(`the checker reached no verdict about ${journal.runId}: ${stderr.trim()}`);
  const report = JSON.parse(stdout);
  writeFileSync(join(dirname(path), basename(path).replace("journal", "report")), JSON.stringify(report, null, 2) + "\n");
  return { journal, report, verified: code };
}

export const explainChecks = (report) => `${report.verdict}\n${report.checks.map((c) => `  ${c.ok ? "ok  " : "FAIL"}  ${c.label}: ${c.detail}`).join("\n")}\n`;
