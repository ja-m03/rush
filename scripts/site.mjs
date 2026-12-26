// Packs the recorded page for somebody else to host or to open: dist/site is
// the page, dist/serve.mjs shows it on any computer that has Node.
import { copyFileSync, cpSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { build, root, run } from "./lib.mjs";
import { releaseCheck } from "./release.mjs";
import { buildWeb } from "./web.mjs";

export const dist = join(root, "dist");

/** GitHub Pages keeps a project below its name, so that is where the page has to expect itself. */
export function basePath(given) {
  // A repository called name.github.io is a site of its own, not a folder of one.
  const base = given === "/" || /^\/[\w-]+\.github\.io\/?$/i.test(given ?? "") ? "" : (given ?? "/rush").replace(/\/$/, "");
  if (base && !/^(\/[A-Za-z0-9._-]+)+$/.test(base)) throw new Error(`${given} is no path. Write it like this: --base /rush, or --base / for a site of its own`);
  return base;
}

export async function packSite({ base = "", dir = dist, without } = {}) {
  await Promise.all([build(), buildWeb({ base, without })]);
  const site = join(dir, "site");
  rmSync(site, { recursive: true, force: true }); // only what this makes, a candidate may lie beside it
  mkdirSync(dir, { recursive: true });
  cpSync(join(root, "web", "out"), site, { recursive: true });
  writeFileSync(join(site, ".nojekyll"), ""); // without it GitHub leaves out every folder that begins with _
  copyFileSync(join(root, "scripts", "serve.mjs"), join(dir, "serve.mjs"));
  writeFileSync(join(dir, "README.txt"), `This is the recorded page of RUSH. Everything in it was measured and stored, nothing runs live.

To look at it, with Node 22 or newer, in this folder:

  node serve.mjs${base ? ` --base ${base}` : ""}

Then open http://127.0.0.1:8099${base}/

${base ? `It was built to live below ${base}, so opening index.html as a file does not work.` : "Opening index.html as a file does not work, because the page loads its recordings."}
`);
  await run(process.execPath, ["--check", join(dir, "serve.mjs")], { capture: true });
  return { dir, site, base, rules: await releaseCheck(site, { base }) };
}
