// What an operator sees: the metrics as Prometheus reads them, the service's own
// view of its last minutes, and whether the dashboards ask for things that exist.
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { expect, machine, revision, root } from "./lib.mjs";

const json = async (url) => {
  const r = await fetch(url, { signal: AbortSignal.timeout(15_000) });
  return { status: r.status, body: await r.json() };
};

/** All series of one program by name, and the traces its slow buckets lead to. */
export async function scrape(origin) {
  const r = await fetch(`${origin}/metrics`, { headers: { accept: "application/openmetrics-text; version=1.0.0" }, signal: AbortSignal.timeout(15_000) });
  expect(r.status === 200, `${origin}/metrics: ${r.status}`);
  const series = new Map(), exemplars = [], text = await r.text();
  for (const line of text.split("\n")) {
    if (!line || line.startsWith("#")) continue;
    const [sample, exemplar] = line.split(" # "), at = /^(\S+?\{.*\}|\S+) (\S+)/.exec(sample);
    series.set(at[1], Number(at[2]));
    if (exemplar) exemplars.push({ series: at[1], trace: /trace="([^"]+)"/.exec(exemplar)?.[1], seconds: Number(exemplar.split("} ")[1].split(" ")[0]) });
  }
  return { series, exemplars, bytes: text.length };
}
export const programsOf = (stack) => ({ api: stack.origin, worker: stack.workerOrigin, provider: stack.providerOrigin });
export const scrapeAll = async (stack) => Object.fromEntries(await Promise.all(Object.entries(programsOf(stack)).map(async ([name, origin]) => [name, await scrape(origin)])));

/** Every label value of the project's own series. None may be somebody's or something's number. */
export function named(all) {
  const values = new Set();
  for (const { series } of Object.values(all)) for (const name of series.keys()) if (name.startsWith("rush_")) for (const [, v] of name.matchAll(/="([^"]*)"/g)) values.add(v);
  return [...values].filter((v) => /(?:^|[^a-z])(run|req|buyer|hold|chk|ord|cmd|evt|wrk|auth|eff|svc)[_-][a-z0-9]+|^[A-Y]-\d\d$/.test(v) && !/^wrk$/.test(v));
}

export const view = async (origin, after = 0) => {
  const { status, body } = await json(`${origin}/local/operations?after=${after}`);
  expect(status === 200, `the operations view: ${status}`);
  return body;
};
export const traceOf = async (origin, id) => {
  const { status, body } = await json(`${origin}/local/traces/${id}`);
  expect(status === 200, `trace ${id}: ${status} ${JSON.stringify(body)}`);
  return body;
};
export const historyOf = async (origin, run, seat) => (await json(`${origin}/v1/runs/${run}/seats/${seat}/history`)).body;

/** Every metric and label the dashboard and the rules ask for, compared with what the programs offer. */
export function asked(all) {
  const offered = new Map([["up", new Set(["job"])]]), added = ["program", "job", "instance"]; // by Prometheus, see prometheus.yml
  for (const { series } of Object.values(all)) for (const name of series.keys()) {
    const metric = name.split("{")[0], labels = offered.get(metric) ?? new Set(added);
    for (const [, l] of name.matchAll(/[{,](\w+)="/g)) labels.add(l);
    offered.set(metric, labels);
  }
  const { panels } = JSON.parse(readFileSync(join(root, "deploy", "grafana", "dashboards", "rush.json"), "utf8"));
  const rules = [...readFileSync(join(root, "deploy", "prometheus", "rules.yml"), "utf8").matchAll(/^\s+expr: (.*)$/gm)].map((m) => m[1]);
  const queries = [...panels.flatMap((p) => p.targets.map((t) => [p.title, t.expr])), ...rules.map((r) => ["rule", r])], wrong = [];
  for (const [where, q] of queries) {
    const found = [...q.matchAll(/\b(rush_\w+|up)\b(?:\{([^}]*)\})?/g)];
    if (!found.length) wrong.push(`${where}: no metric in ${q}`);
    const wanted = [...q.matchAll(/\b(?:by|without) \(([^)]*)\)/g)].flatMap((m) => m[1].split(",").map((s) => s.trim()));
    for (const [, metric, filter = ""] of found) {
      if (!offered.has(metric)) { wrong.push(`${where}: nobody offers ${metric}`); continue; }
      for (const l of [...wanted, ...[...filter.matchAll(/(\w+)(?:=~|!~|!=|=)"/g)].map((m) => m[1])]) if (!offered.get(metric).has(l)) wrong.push(`${where}: ${metric} has no ${l}`);
      for (const [, l, v] of filter.matchAll(/(\w+)(?:!=|=)"([^"]*)"/g))
        if (l === "program" ? !Object.hasOwn(all, v) || ![...all[v].series.keys()].some((n) => n.split("{")[0] === metric) : metric !== "up" && ![...Object.values(all)].some(({ series }) => [...series.keys()].some((n) => n.startsWith(`${metric}{`) && n.includes(`${l}="${v}"`)))) wrong.push(`${where}: ${metric} never has ${l} ${v}`);
    }
  }
  const mute = panels.filter((p) => !p.description || p.description.length < 40).map((p) => p.title);
  // A runbook that sends somebody to a chart, or to a line of a trace in the page, has to use its name.
  const page = ["components/Operations.tsx", "lib/operations.ts"].map((f) => readFileSync(join(root, "web", "src", ...f.split("/")), "utf8")).join("\n");
  for (const file of ["projection-lag", "delayed-settlement"]) for (const [, title] of readFileSync(join(root, "docs", "runbooks", `${file}.md`), "utf8").matchAll(/(?<!\*)\*([A-Z][^*\n]+)\*(?!\*)/g))
    if (!panels.some((p) => p.title === title) && !page.includes(`"${title}"`) && !page.includes(`>${title}<`)) wrong.push(`${file}.md: nothing is called ${title}`);
  return { panels: panels.length, rules: rules.length, queries: queries.length, wrong, mute };
}

/** The containers a sale needs, and the ones it does not. */
export function containers() {
  const text = readFileSync(join(root, "compose.yaml"), "utf8").replaceAll("\r\n", "\n").replace(/^\s*#.*\n/gm, ""), services = {};
  let name;
  for (const line of text.split("\nservices:\n")[1].split("\nvolumes:\n")[0].split("\n")) {
    const head = /^ {2}(\w+):$/.exec(line);
    if (head) services[name = head[1]] = ""; else if (name) services[name] += `${line}\n`;
  }
  const optional = Object.keys(services).filter((s) => /profiles: \[observe\]/.test(services[s])), core = Object.keys(services).filter((s) => !optional.includes(s));
  const leaning = core.filter((s) => optional.some((o) => services[s].includes(o)));
  const published = Object.values(services).flatMap((s) => [...s.matchAll(/ports: \[(.*)\]/g)].map((m) => m[1]));
  // What is downloaded is pinned by its digest. The one image made here has
  // none in advance: it has to be built by this file, from pinned images only,
  // and nobody may look for its name in a registry.
  const imageOf = (s) => /^ {4}image: (\S+)/m.exec(s)?.[1], pinned = (image) => /@sha256:[0-9a-f]{64}$/.test(image);
  const bases = [...readFileSync(join(root, "deploy", "Dockerfile"), "utf8").matchAll(/^FROM (?:--\S+ )*(\S+)(?: AS (\S+))?/gim)], stages = bases.map((b) => b[2]);
  const built = new Set(Object.values(services).filter((s) => /^ {4}build: .*dockerfile: deploy\/Dockerfile/m.test(s) && /^ {4}pull_policy: build\b/m.test(s)).map(imageOf));
  const ownImage = (s) => built.has(imageOf(s)) && /^ {4}pull_policy: (build|never)\b/m.test(s);
  const unpinned = [...Object.entries(services).filter(([, s]) => !pinned(imageOf(s) ?? "") && !ownImage(s)).map(([s]) => s),
    ...bases.map((b) => b[1]).filter((image) => !pinned(image) && !stages.includes(image) && image !== "scratch").map((image) => `deploy/Dockerfile: ${image}`)];
  return { core, optional, leaning, published, unpinned, dockerSocket: /docker\.sock/.test(text) };
}

/** Writes down what the view says now, with what is needed to follow each late payment to its seat. */
export async function recordOperations(stack, file, happened) {
  const seen = await view(stack.origin), late = seen.payments.filter((p) => p.trace && (p.state === "unresolved" || p.tookMs > seen.lateMs));
  const traces = {}, seats = {};
  for (const { trace, runId, seatId } of late) {
    traces[trace] ??= await traceOf(stack.origin, trace);
    seats[`${runId}/${seatId}`] ??= await historyOf(stack.origin, runId, seatId);
  }
  const recording = { schema: 1, kind: "rush.operations", source: "measured", recordedAt: seen.at, revision: await revision(), environment: machine(), happened, view: seen, traces, seats };
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, JSON.stringify(recording) + "\n");
  return { payments: seen.paymentsTotal, shown: seen.payments.length, late: late.length, traces: Object.keys(traces).length, samples: seen.samples.length, bytes: JSON.stringify(recording).length };
}
