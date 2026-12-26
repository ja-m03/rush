// Looks at a disposable stack from outside while a load runs: what each program
// reports about itself, what every database session waits for, and how much
// processor time each program takes, the load generators included.
import { spawn } from "node:child_process";
import { cpus } from "node:os";
import { join } from "node:path";
import { pgExe, root, sleep, windows } from "./lib.mjs";

/** The text a program answers at /metrics, as a map from series to number. A route
 *  is a label too, and has braces of its own. */
export function parseMetrics(text) {
  const out = new Map();
  for (const line of text.split("\n")) {
    if (!line || line[0] === "#") continue;
    const m = /^([a-z_A-Z0-9]+(?:\{.*\})?) (\S+)$/.exec(line);
    if (m) out.set(m[1], Number(m[2]));
  }
  return out;
}

const scrape = async (origin) => {
  try { return parseMetrics(await (await fetch(`${origin}/metrics`, { signal: AbortSignal.timeout(3000) })).text()); } catch { return null; }
};

const busyNow = () => cpus().reduce((a, { times: t }) => ({ idle: a.idle + t.idle, all: a.all + t.user + t.nice + t.sys + t.irq + t.idle }), { idle: 0, all: 0 });

/** Starts a program that prints one line of JSON for each look. */
function stream(command, args, input, onLine, env = {}) {
  const child = spawn(command, args, { windowsHide: true, stdio: ["pipe", "pipe", "ignore"], env: { ...process.env, ...env } });
  let rest = "";
  child.on("error", () => {});
  child.stdin.on("error", () => {});
  child.stdout.on("data", (d) => {
    const lines = (rest + d).split(/\r?\n/);
    rest = lines.pop();
    for (const l of lines) if (l.startsWith("{")) { try { onLine(JSON.parse(l)); } catch { /* half a line at the end */ } }
  });
  child.stdin.write(input);
  return () => new Promise((ok) => { child.on("close", ok); child.kill(); });
}

// One session that asks four times a second. A session is counted by what it waits
// for. "running" means that it has the processor, or wants it.
const sessionsSQL = `SELECT json_build_object('at', (extract(epoch FROM clock_timestamp()) * 1000)::bigint, 'sessions', (SELECT coalesce(jsonb_agg(x), '[]') FROM (
  SELECT application_name AS app, state, coalesce(wait_event_type || ':' || wait_event, 'running') AS waits, left(regexp_replace(query, '\\s+', ' ', 'g'), 90) AS doing, count(*)::int AS n
  FROM pg_stat_activity WHERE backend_type = 'client backend' AND pid <> pg_backend_pid() AND state <> 'idle' GROUP BY 1, 2, 3, 4) x));`;

/** Processor time by program, only of programs that were started from this folder. */
const processorScript = (folder) => `$ErrorActionPreference='SilentlyContinue'
while ($true) { $t=@{}; Get-Process api,api-before,worker,provider,harness,sim,k6,postgres,redis-server,psql,node | Where-Object { $_.Path -like '${folder}*' -or $_.Name -eq 'node' } | ForEach-Object { $t[($_.Name -replace "-before","")] += $_.TotalProcessorTime.TotalSeconds }
$j = ($t.GetEnumerator() | ForEach-Object { '"' + $_.Key + '":' + $_.Value.ToString([Globalization.CultureInfo]::InvariantCulture) }) -join ','
[Console]::WriteLine('{"at":' + [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds() + ',"seconds":{' + $j + '}}'); Start-Sleep -Milliseconds 1000 }
`;

/** Watches until stop() is called, which answers with everything that was seen. */
export async function watch(stack, { every = 500 } = {}) {
  if (!stack.disposable) throw new Error("only a disposable stack is measured");
  const programs = { api: stack.origin, worker: stack.workerOrigin, provider: stack.providerOrigin };
  const seen = { startedAt: Date.now(), looks: [], sessions: [], processor: [] };
  const admin = stack.toolEnv().RUSH_ADMIN_DATABASE_URL;
  const endSessions = stream(pgExe("psql"), ["-XAtq", admin], `${sessionsSQL.slice(0, -1)} \\watch 0.25\n`, (l) => seen.sessions.push(l), { PGAPPNAME: "rush-bench" });
  const endProcessor = windows ? stream("powershell.exe", ["-NoProfile", "-NonInteractive", "-EncodedCommand", Buffer.from(processorScript(root.replaceAll("'", "''")), "utf16le").toString("base64")], "", (l) => seen.processor.push(l)) : async () => {};
  const look = async () => {
    const [api, worker, provider] = await Promise.all(Object.values(programs).map(scrape));
    return { at: Date.now(), host: busyNow(), api, worker, provider };
  };
  seen.looks.push(await look());
  let on = true;
  const loop = (async () => { while (on) { await sleep(every); if (on) seen.looks.push(await look()); } })();
  return async () => { // always call this, also after a failure, or the program never ends
    on = false;
    await loop;
    seen.looks.push(await look());
    await Promise.all([endSessions(), endProcessor()]);
    return seen;
  };
}
