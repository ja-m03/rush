// The release guard. It reads a finished site as a stranger would, file by file,
// and refuses it when something in it is invented, missing, private, or would
// make a visitor's browser ask the local service.
import { createHash } from "node:crypto";
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { homedir, hostname, userInfo } from "node:os";
import { basename, extname, join, posix, relative, sep } from "node:path";
import { crc32 } from "node:zlib";
import { exe, bin, revision, root, run } from "./lib.mjs";

const files = (dir) => readdirSync(dir, { recursive: true, withFileTypes: true }).filter((e) => e.isFile()).map((e) => relative(dir, join(e.parentPath, e.name)).split(sep).join("/")).sort();
const sha256 = (bytes) => createHash("sha256").update(bytes).digest("hex");
const plain = (html) => html.replaceAll("&amp;", "&").replaceAll("&#x27;", "'").replaceAll("&quot;", '"');

/** What a finished page consists of. Everything else has no business there. */
const belongs = [/^(404\/|_not-found\/)?index\.html$/, /^404\.html$/, /^\.nojekyll$/, /^(\w[\w-]*\/)?(index|__next[\w.$-]*)(\/[\w.$-]+)*\.txt$/, /^_next\/static\/[\w./-]+\.(js|css|woff2|svg)$/, /^licenses\/[\w-]+\.txt$/, /^source\/\w+\.go\.txt$/,
  /^recordings\/(recovery|operations)\.json$/, /^recordings\/[\w-]+(\/[\w-]+){0,2}\/[\w-]+\.(json|txt)$/, /^[\w-]+\.(ico|svg|png)$/];

/** Words and shapes that must not be in it, whoever wrote them. */
const shapes = [
  ["a private key", /-----BEGIN [A-Z ]*PRIVATE KEY-----/], ["a cloud or GitHub token", /\b(AKIA[0-9A-Z]{16}|gh[pousr]_\w{36}|github_pat_\w{40,}|sk-[\w-]{32,})\b/],
  ["a database address with a password", /\b(postgres(ql)?|redis):\/\/[^\s:/@"']*:[^\s@"']{4,}@/], ["a bearer token", /\bBearer [A-Za-z0-9_-]{24,}/],
  ["a control session", /rush_control=\w+/], ["a line of a raw log", /"time":"[^"]+","level":"(DEBUG|INFO|WARN|ERROR)"/],
  ["somebody's folder", /([A-Za-z]:(\\\\?|\/)Users(\\\\?|\/)|\/home\/|\/Users\/)[\w.-]+/],
];

/** Values that are secret or personal on the computer that built it. They are compared, never printed. */
function ownValues() {
  const own = [["the home folder", homedir()], ["the name of this computer", hostname()]], env = join(root, ".env.local");
  const user = userInfo().username;
  if (user.length > 4 && !["runner", "runneradmin"].includes(user)) own.push(["the user name", user]);
  if (existsSync(env)) for (const [, key, value] of readFileSync(env, "utf8").matchAll(/^([A-Z_]+)=(\S{8,})$/gm)) own.push([`the local ${key}`, value]);
  // Whole and as written: a computer may well be called like an ordinary word.
  return own.filter(([, v]) => v && v.length > 4).map(([what, v]) => [what, new RegExp(`(?<!\\w)${v.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}(?!\\w)`)]);
}

/** Addresses on this computer, with a scheme. "localhost" alone is in every browser polyfill. */
const local = /\b(?:https?|wss?):\/\/(?:localhost|127\.\d+\.\d+\.\d+|0\.0\.0\.0|\[::1?\])(?::\d+)?/;

/**
 * Every rule about a site in a folder that was built to live below `base`.
 * Resolves to a list of { rule, ok, found, problems }.
 */
export async function releaseCheck(site, { base = "" } = {}) {
  const all = files(site), have = new Set(all), rules = [];
  const text = new Map(all.filter((f) => !/\.(woff2|ico|png)$/.test(f)).map((f) => [f, readFileSync(join(site, f), "utf8")]));
  const rule = (name, found, problems) => rules.push({ rule: name, ok: !problems.length, found, problems: problems.slice(0, 12) });
  const exists = (path) => have.has(path) || have.has(posix.join(path, "index.html").replace(/^\.\//, ""));

  rule("only files that belong to the page", `${all.length} files, ${all.reduce((n, f) => n + statSync(join(site, f)).size, 0)} bytes`, all.filter((f) => !belongs.some((b) => b.test(f))).map((f) => `${f} does not belong there`));

  // Links and assets.
  const broken = [], outside = new Set(); let links = 0;
  const follow = (from, target) => {
    links++;
    if (/^(data|blob|about):/.test(target)) return;
    if (/^([a-z]+:)?\/\//i.test(target)) { outside.add(target); broken.push(`${from}: ${target} leads to another host`); return; }
    const [path, anchor = ""] = decodeURIComponent(target).replace(/\?[^#]*/, "").split("#");
    let file = from;
    if (path.startsWith("/")) {
      if (base && path !== base && !path.startsWith(`${base}/`)) { broken.push(`${from}: ${path} is not below ${base}`); return; }
      file = path.slice(base.length + 1);
    } else if (path) file = posix.join(posix.dirname(from), path);
    if (path && !exists(file.replace(/\/$/, "") || "index.html")) broken.push(`${from}: ${target} is missing`);
    else if (anchor) {
      const page = text.get(path ? (have.has(file) ? file : posix.join(file.replace(/\/$/, "") || ".", "index.html")) : from) ?? "";
      if (!page.includes(`id="${anchor}"`)) broken.push(`${from}: nothing on that page is called #${anchor}`);
    }
  };
  for (const [f, body] of text) {
    if (f.endsWith(".html")) for (const [, , target] of body.matchAll(/<[^>]*\s(href|src)="([^"]*)"/g)) follow(f, plain(target));
    if (f.endsWith(".css")) for (const [, target] of body.matchAll(/url\(["']?([^"')]+)["']?\)/g)) follow(f, target);
    // Programs name the parts they load later. All of those are next to them.
    if (f.endsWith(".js")) for (const [part] of body.matchAll(/static\/(?:chunks|media)\/[\w.~/-]+\.(?:js|css|woff2)/g)) { links++; if (!have.has(`_next/${part}`)) broken.push(`${f}: ${part} is missing`); }
  }
  rule("every link and every asset is there, below the right path", `${links} references`, broken);

  // Evidence.
  const wrong = [], folders = all.filter((f) => /^recordings\/.+\/recording\.json$/.test(f)).map((f) => posix.dirname(f)), now = await revision(), listed = new Set(["recordings/recovery.json", "recordings/operations.json"]);
  const parsed = (f) => { try { return JSON.parse(text.get(f)); } catch { wrong.push(`${f} cannot be read`); return null; } };
  for (const dir of folders) {
    const index = parsed(`${dir}/recording.json`);
    listed.add(`${dir}/recording.json`);
    if (!index) continue;
    if (index.source !== "measured") wrong.push(`${dir} says it is ${index.source ?? "of unknown origin"}, not measured`);
    if (index.revision !== now) wrong.push(`${dir} was recorded by ${index.revision}, the source is ${now}`);
    if (index.verdict !== index.expected) wrong.push(`${dir} ended with ${index.verdict}, not ${index.expected}`);
    for (const f of index.files ?? []) {
      listed.add(`${dir}/${f.path}`);
      if (!have.has(`${dir}/${f.path}`)) wrong.push(`${dir}/${f.path} is missing`);
      else if (sha256(readFileSync(join(site, dir, f.path))) !== f.sha256) wrong.push(`${dir}/${f.path} was changed after it was recorded`);
    }
  }
  for (const f of all.filter((x) => x.startsWith("recordings/"))) if (!listed.has(f)) wrong.push(`${f} belongs to no recording`);
  for (const f of ["recordings/recovery.json", "recordings/operations.json"]) { const r = have.has(f) ? parsed(f) : null; if (r?.source !== "measured") wrong.push(`${f} is not a measured recording`); else if (r.revision !== now) wrong.push(`${f} was recorded by ${r.revision}, the source is ${now}`); }
  for (const [f, body] of text) if (f.startsWith("recordings/") && /"(source|origin|kind)":\s*"[^"]*(illustrative|fixture|sample|example|invented)|\binvented\b|\billustrative\b/i.test(body)) wrong.push(`${f} calls itself a sample`);
  if (folders.length < 11) wrong.push(`only ${folders.length} recordings`);
  if (folders.length) {
    const checker = bin("export"), { stdout } = await run(checker, ["check", ...folders.map((d) => join(site, ...d.split("/")))], { capture: true, allow: [0, 1, 2] });
    const seen = stdout.trim() ? JSON.parse(`[${stdout.trim().replace(/\n\}\n\{/g, "\n},\n{")}]`) : [];
    seen.forEach((r, i) => { if (r.verdict !== "VALID") wrong.push(`${folders[i]}: ${basename(exe("export"))} says ${r.verdict}, ${r.checks?.filter((c) => !c.ok).map((c) => c.id).join()}`); });
    if (seen.length !== folders.length) wrong.push(`${seen.length} of ${folders.length} recordings were checked`);
  }
  rule("every recording is measured, whole, and from this source", `${folders.length + 2} recordings, ${now}`, wrong);

  // The local service.
  const calls = [];
  for (const [f, body] of text) {
    if (/\.(html|js|css|json)$/.test(f) && local.test(body)) calls.push(`${f} names ${local.exec(body)[0]}`);
    if (/\.html$/.test(f) && /__RUSH_LOCAL__\s*=/.test(body)) calls.push(`${f} says that the local service delivers it`);
  }
  rule("nothing points to a service on this computer", "addresses in pages, programs, styles and recordings", calls);

  // Private things.
  const leaks = [], own = ownValues();
  for (const [f, body] of text) {
    for (const [what, shape] of shapes) if (shape.test(body)) leaks.push(`${f} holds ${what}`);
    for (const [what, value] of own) if (value.test(body)) leaks.push(`${f} holds ${what}`);
    if (!f.startsWith("licenses/") && /[\w.+-]+@[\w-]+\.(com|org|net|io|dev)\b/.test(body)) leaks.push(`${f} holds an e-mail address`);
  }
  rule("no secret, no control session, no raw log, nothing about who built it", `${shapes.length} kinds, ${own.length} values of this computer`, leaks);
  return rules;
}

/** Why a browser would refuse a PNG, or null. A moving one has to begin with a whole picture, and later parts must lie inside it. */
export function pictureFault(png) {
  if (png.toString("latin1", 1, 4) !== "PNG") return "is no PNG";
  let width, height, first = true, end = false;
  for (let at = 8; at + 12 <= png.length;) {
    const n = png.readUInt32BE(at), type = png.toString("latin1", at + 4, at + 8), at0 = at + 8;
    if (at0 + n + 4 > png.length) return "ends in the middle";
    if (png.readUInt32BE(at0 + n) !== crc32(png.subarray(at + 4, at0 + n))) return `has a damaged ${type}`;
    if (type === "IHDR") [width, height] = [png.readUInt32BE(at0), png.readUInt32BE(at0 + 4)];
    if (type === "IDAT") first = false;
    if (type === "fcTL") {
      const [w, h, x, y] = [4, 8, 12, 16].map((o) => png.readUInt32BE(at0 + o));
      if (first && (w !== width || h !== height || x || y)) return `begins with ${w}x${h} of ${width}x${height}, which browsers refuse`;
      if (x + w > width || y + h > height) return "has a part beside the picture";
    }
    end = type === "IEND"; at = at0 + n + 4;
  }
  return end ? null : "ends in the middle";
}

/** Links in the documents, and what the gates last said. `coming` are reports of gates that are still running or come later. */
export function documentsCheck(coming) {
  const soon = [coming ?? []].flat();
  const place = (file, name) => { const lines = readFileSync(join(root, file), "utf8").split(/\r?\n/), word = new RegExp(`(?<!\\w)${name.replace(/[$.]/g, "\\$&")}(?!\\w)`); return lines.flatMap((l, i) => (word.test(l) ? [i + 1] : [])); };
  const docs = ["README.md", "AI_USAGE.md", ...files(join(root, "docs")).filter((f) => f.endsWith(".md")).map((f) => `docs/${f}`)], problems = [], seen = new Set(); let links = 0;
  const slug = (h) => h.toLowerCase().replace(/[`*_]|\[([^\]]*)\]\([^)]*\)/g, "$1").replace(/[^\p{L}\p{N} -]/gu, "").trim().replaceAll(" ", "-");
  const private_ = /^(\.data|\.tools|\.env|rush-brief|bin|dist|node_modules)(\/|$)/;
  for (const doc of docs) {
    const body = readFileSync(join(root, doc), "utf8").replace(/```[\s\S]*?```/g, "");
    // A link to a line promises a name. The line has to have it, also after the code above it has grown.
    for (const [, name, target, line] of body.matchAll(/\[`([^`]+)`\]\(([^)#\s]+)#L(\d+)\)/g)) {
      const file = posix.join(posix.dirname(doc), target);
      if (existsSync(join(root, file)) && !place(file, name).includes(Number(line))) problems.push(`${doc}: ${name} is not on line ${line} of ${file}, but on ${place(file, name).slice(0, 4).join(", ") || "none"}`);
    }
    for (const [, target] of body.matchAll(/\]\(([^)\s]+)\)/g)) {
      links++;
      if (/^https?:/.test(target)) continue; // looking those up would need the network
      const [path, anchor] = decodeURIComponent(target).split("#"), file = path ? posix.join(posix.dirname(doc), path) : doc;
      if (private_.test(file)) problems.push(`${doc}: ${target} is not in the repository`);
      else if (!soon.includes(file) && !existsSync(join(root, file))) problems.push(`${doc}: ${target} is missing`);
      else if (extname(file) === ".png" && !soon.includes(file) && !seen.has(file)) { seen.add(file); const fault = pictureFault(readFileSync(join(root, file))); if (fault) problems.push(`${doc}: ${target} ${fault}`); }
      else if (anchor && !soon.includes(file) && extname(file) === ".md" && ![...readFileSync(join(root, file), "utf8").matchAll(/^#+ (.*)$/gm)].some(([, h]) => slug(h) === anchor)) problems.push(`${doc}: ${target}, no such heading`);
    }
  }
  return { rule: "every link in the documents leads somewhere", ok: !problems.length, found: `${links} links in ${docs.length} documents, ${seen.size} pictures`, problems };
}
/** The workflows may read, run what anybody can run here, and use only code at a revision that somebody looked at. */
export function workflowsCheck(dir = join(root, ".github", "workflows")) {
  const problems = [], names = existsSync(dir) ? readdirSync(dir).filter((f) => /\.ya?ml$/.test(f)) : []; let uses = 0;
  if (!names.includes("check.yml") || !names.includes("publish.yml")) problems.push("check.yml and publish.yml have to be there");
  for (const f of names) {
    const body = readFileSync(join(dir, f), "utf8").replace(/^\s*#.*$/gm, ""), say = (what) => problems.push(`${f} ${what}`), publishes = f === "publish.yml";
    for (const [, what] of body.matchAll(/uses:\s*(\S+)/g)) { uses++; if (!/^actions\/[\w-]+@[0-9a-f]{40}$/.test(what)) say(`uses ${what}, not one of GitHub's own actions at a fixed revision`); }
    const granted = [...body.matchAll(/^\s+([\w-]+): (write|admin)\b.*$/gm)].map((m) => m[1]).sort().join();
    if (granted !== (publishes ? "id-token,pages" : "")) say(`may write: ${granted || "nothing, so it cannot publish"}`);
    if (!/^permissions:/m.test(body) || /write-all|read-all/.test(body)) say("does not say what it may do");
    if (/^\s+schedule:|pull_request_target|workflow_run|repository_dispatch|self-hosted/m.test(body)) say("can start by itself or run where it should not");
    if (publishes && (/^\s+(push|pull_request|release)\b/m.test(body) || !/vars\.RUSH_PUBLISH == 'yes'/.test(body))) say("could publish without the owner");
    if (/secrets\./.test(body)) say("asks for a secret");
    if (/--heavy|CONFIRM_HEAVY|rush\.mjs (bench|audience)/.test(body)) say("runs a heavy workload");
    if ((body.match(/runs-on:/g) ?? []).length !== (body.match(/timeout-minutes:/g) ?? []).length) say("has a job without a time limit");
    if (/run:.*\$\{\{/.test(body)) say("puts a value from outside into a command");
  }
  return { rule: "the workflows only read, except where the owner publishes, and use fixed revisions", ok: !problems.length, found: `${names.join(", ")}, ${uses} uses of actions`, problems };
}

export async function gatesCheck(but = []) {
  const now = await revision(), dir = join(root, "evidence", "gates"), problems = [];
  const names = [...Array.from({ length: 20 }, (_, i) => `p${String(i).padStart(2, "0")}`), "containers"].filter((n) => !but.includes(n));
  for (const n of names) {
    const file = join(dir, `${n}.json`), g = existsSync(file) ? JSON.parse(readFileSync(file, "utf8")) : null;
    if (!g) problems.push(`${n} has no report`);
    else if (g.verdict !== "passed" || g.source !== "measured" || g.steps.some((s) => !s.ok)) problems.push(`${n} did not pass`);
    else if (g.revision !== now) problems.push(`${n} passed for ${g.revision}, the source is ${now}`);
  }
  return { rule: "every gate passed, for this source", ok: !problems.length, found: `${names.length} reports, ${now}`, problems };
}
export const tell = (rules) => rules.map((r) => `${r.ok ? "ok  " : "FAIL"}  ${r.rule}\n      ${r.ok ? r.found : r.problems.join("\n      ")}`).join("\n");
