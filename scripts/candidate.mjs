// The release candidate: one folder with the source as somebody would clone it,
// the finished page, and a list of what every file has to be. It stays on this
// computer. Nothing is sent, tagged or committed.
import { createHash } from "node:crypto";
import { cpSync, existsSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { join, relative, sep } from "node:path";
import { freshCheckout } from "./fresh.mjs";
import { expect, revision, root } from "./lib.mjs";
import { documentsCheck, gatesCheck, tell, workflowsCheck } from "./release.mjs";
import { claimsCheck } from "./claims.mjs";
import { dist, packSite } from "./site.mjs";

export const NAME = "rush-rc1", candidateDir = join(dist, NAME);
const files = (dir) => readdirSync(dir, { recursive: true, withFileTypes: true }).filter((e) => e.isFile()).map((e) => relative(dir, join(e.parentPath, e.name)).split(sep).join("/")).sort();
const sha256 = (file) => createHash("sha256").update(readFileSync(file)).digest("hex");

/** Compares every file of a candidate with its list. */
export function candidateCheck(dir = candidateDir) {
  const listed = new Map(readFileSync(join(dir, "SHA256SUMS"), "utf8").trim().split("\n").map((l) => [l.slice(66), l.slice(0, 64)])), have = files(dir).filter((f) => f !== "SHA256SUMS");
  const problems = [...have.filter((f) => !listed.has(f)).map((f) => `${f} is not on the list`), ...[...listed].filter(([f, sum]) => !existsSync(join(dir, f)) || sha256(join(dir, f)) !== sum).map(([f]) => `${f} is missing or was changed`)];
  return { rule: "every file of the candidate is the one on its list", ok: !problems.length, found: `${have.length} files`, problems };
}

export async function makeCandidate({ but = [], coming } = {}) {
  const rules = [documentsCheck(coming), claimsCheck(), workflowsCheck(), await gatesCheck(but)];
  expect(rules.every((r) => r.ok), `this is not ready to be a candidate\n${tell(rules)}`);
  const building = `${candidateDir}.new`;
  rmSync(building, { recursive: true, force: true });
  const page = await packSite({ base: "", dir: join(building, "page") });
  expect(page.rules.every((r) => r.ok), tell(page.rules));
  const fresh = await freshCheckout();
  try {
    expect(!fresh.private.length, `git would keep ${fresh.private}`);
    cpSync(fresh.to, join(building, "source"), { recursive: true });
  } finally { fresh.remove(); }
  const source = await revision();
  writeFileSync(join(building, "CANDIDATE.json"), `${JSON.stringify({ name: NAME, source, madeAt: new Date().toISOString(), published: false, rules: [...rules, ...page.rules].map((r) => ({ rule: r.rule, found: r.found })) }, null, 2)}\n`);
  writeFileSync(join(building, "START.txt"), `RUSH, release candidate 1. Source ${source}. Not published.

The recorded page, with Node 22 or newer and nothing else. In this folder:

  node page/serve.mjs

Then open http://127.0.0.1:8099

Everything, on Windows x64. In the folder source:

  node scripts/rush.mjs bootstrap
  node scripts/rush.mjs demo

Then open http://127.0.0.1:8090. Begin with source/README.md.
SHA256SUMS lists every file.
`);
  const all = files(building);
  writeFileSync(join(building, "SHA256SUMS"), all.map((f) => `${sha256(join(building, f))}  ${f}\n`).join(""));
  mkdirSync(dist, { recursive: true });
  rmSync(candidateDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
  renameSync(building, candidateDir);
  return { dir: candidateDir, source, files: all.length, rules: [...rules, ...page.rules, candidateCheck()] };
}
export const candidatePath = relative(root, candidateDir);
