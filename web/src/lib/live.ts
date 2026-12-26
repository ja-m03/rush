import { type Judged, parseCrowd, type Tick } from "./crowd";
import { type Name, parseDrill, type Played, STATES } from "./drills";
import { parseHistory } from "./evidence";
import { follow, type Io, type LinkState } from "./link";
import { parseTrace, parseView, type Trace, type View } from "./operations";
import { type Watched, watchRun } from "./spectator";
import { parseRun, type Run } from "./trace";

/** One request to the local service. Exists only in local mode. */
async function ask(method: "GET" | "POST" | "DELETE", path: string, body?: object) {
  let response: Response;
  try {
    response = await fetch(path, { method, headers: { "Content-Type": "application/json" }, body: body && JSON.stringify(body), signal: AbortSignal.timeout(20_000) });
  } catch { throw new Error("The local service did not answer. Is it still running? Start it with: rush up"); }
  const answer = await response.json();
  if (!response.ok) throw new Error(`${answer.message} (${answer.code}, request ${answer.requestId})`);
  return answer;
}

/** Has the service run a scenario with real clients. */
export async function runLive(name: "duel" | "waiting-room"): Promise<{ trace: unknown; report: unknown }> {
  await ask("POST", "/local/session");
  return ask("POST", "/local/scenarios", { name });
}

export async function raceLive(): Promise<Run> {
  const { trace, report } = await runLive("duel");
  return parseRun(trace, report);
}

/** seq goes up with every change for as long as one service runs, so an answer
 *  that arrives late is recognized. */
export interface CrowdStatus { service: string; seq: number; state: (typeof STATES)[number]; runId?: string; planned: number; now: Tick; message?: string }
export function parseStatus(raw: any): CrowdStatus {
  const n = raw?.now;
  if (typeof raw?.service !== "string" || !STATES.includes(raw?.state) || ![raw.seq, raw.planned, n?.atMs, n?.arrived, n?.waiting, n?.shopping, n?.booked, n?.gone].every(Number.isSafeInteger))
    throw new Error("The service described its crowd in an unknown way.");
  return raw;
}
/** Tells how the crowd is doing, whenever that changes. */
export function followCrowd(news: (s: CrowdStatus) => void, state: (s: LinkState) => void, io?: Io): () => void {
  return follow({
    prepare: async () => news(parseStatus(await ask("GET", "/local/audience"))),
    path: () => "/local/audience/stream",
    receive: (raw) => { news(parseStatus(raw)); return true; },
    state,
  }, io);
}
export const watchSeats = (runId: string, show: (w: Watched) => void) => watchRun(runId, show, { read: (path) => ask("GET", path) });
export async function sendCrowd(): Promise<CrowdStatus> {
  await ask("POST", "/local/session");
  return parseStatus(await ask("POST", "/local/audience", { preset: "smoke" }));
}
export async function stopCrowd(): Promise<CrowdStatus> {
  await ask("POST", "/local/session");
  return parseStatus(await ask("DELETE", "/local/audience"));
}
/** One seat's story as the service has it now. raw is the answer without session numbers. */
export async function seatHistory(runId: string, seatId: string) {
  const answer = await ask("GET", `/v1/runs/${runId}/seats/${seatId}/history`);
  const raw = { ...answer, attempts: answer.attempts?.map(({ backendPid, ...a }: any) => a) };
  return { ...parseHistory(raw, seatId), raw };
}
export async function crowdResult(runId: string): Promise<Judged> {
  const { trace, report } = await ask("GET", `/v1/runs/${runId}/report`);
  return parseCrowd(trace, report);
}

/** What the service says about its experiment. missing names those it cannot run, and why. */
export interface DrillStatus { service: string; seq: number; state: (typeof STATES)[number]; name?: Name; runId?: string; doing?: string; message?: string; missing: Partial<Record<Name, string>> }
export function parseDrillStatus(raw: any): DrillStatus {
  if (typeof raw?.service !== "string" || !STATES.includes(raw?.state) || !Number.isSafeInteger(raw.seq) || typeof raw.missing !== "object" || !raw.missing)
    throw new Error("The service described its experiment in an unknown way.");
  return raw;
}
export function followDrill(news: (s: DrillStatus) => void, state: (s: LinkState) => void, io?: Io): () => void {
  return follow({
    prepare: async () => news(parseDrillStatus(await ask("GET", "/local/drills"))),
    path: () => "/local/drills/stream",
    receive: (raw) => { news(parseDrillStatus(raw)); return true; },
    state,
  }, io);
}
export async function startDrill(name: Name): Promise<DrillStatus> {
  await ask("POST", "/local/session");
  return parseDrillStatus(await ask("POST", "/local/drills", { name }));
}
export async function stopDrill(): Promise<DrillStatus> {
  await ask("POST", "/local/session");
  return parseDrillStatus(await ask("DELETE", "/local/drills"));
}
export async function drillResult(runId: string, name: Name): Promise<Played> {
  const { trace, report } = await ask("GET", `/v1/runs/${runId}/report`);
  return parseDrill(trace, report, name);
}

/** What the service did in the last ten minutes, after the sample one has already. */
export const operations = async (after: number): Promise<View> => parseView(await ask("GET", `/local/operations?after=${after}`));
export const findTrace = async (trace: string): Promise<Trace> => parseTrace(await ask("GET", `/local/traces/${trace}`));
