"use client";
import { type ReactNode, useState } from "react";
import { parseCrowd } from "@/lib/crowd";
import { type Name, parseDrill } from "@/lib/drills";
import { link } from "@/lib/place";
import { frames } from "@/lib/playback";
import { account, at, card, examine, type Index, type Scene } from "@/lib/recording";
import { parseRun } from "@/lib/trace";
import { parseRoom } from "@/lib/waiting";
import { day, time } from "@/lib/words";

/** Every mention of an order has to lead to a receipt in the same account. */
function mentioned(receipts: readonly string[], ...where: unknown[]) {
  const lost = JSON.stringify(where).match(/ord_[a-z0-9]{16}/g)?.find((id) => !receipts.includes(id));
  if (lost) throw new Error(`Incomplete evidence. It mentions the order ${lost}, which has no receipt.`);
}

/** What the page's own readers find in an account. They refuse what does not fit together. */
export function read(scene: Scene, trace: unknown, report: unknown): string {
  switch (scene) {
    case "duel": { const run = parseRun(trace, report), end = frames(run.trace).at(-1)!; if (end.promises.length !== run.report.distinctRefs) throw new Error("Its steps end with other orders than the check counted."); mentioned(run.trace.issued.map((i) => i.ref), trace, report); return `${run.trace.steps.length} steps played in order end with ${end.promises.length === 1 ? "one order" : `${end.promises.length} orders`}, as checked`; }
    case "drill": { const d = parseDrill(trace, report, (trace as { name: Name }).name); mentioned((d.drill.evidence.seat?.receipts ?? []).map((r) => r.orderId), trace); return `${d.drill.steps.length} steps in order, ${d.drill.promises.length} promises kept`; }
    case "line": { const r = parseRoom(trace, report); return `${r.tickets.length} tickets were called in order, and ${r.sales.length} seats sold once`; }
    case "crowd": { const c = parseCrowd(trace, report); return `${c.crowd.totals.planned.toLocaleString("en")} buyers add up to the totals`; }
  }
}
const verdicts: Record<string, string> = {
  ONE_WINNER: "Passed. Every rule held", OVERSOLD: "Failed, as this recording is meant to show. The seat was sold twice", INCOMPLETE: "Incomplete, as this recording is meant to show. The run was stopped halfway",
};
const kB = (n: number) => (n < 1000 ? `${n} B` : `${(n / 1000).toFixed(n < 100_000 ? 1 : 0)} kB`);

/** Copies the address of exactly this moment. */
export function CopyLink({ onTouch }: { onTouch: () => void }) {
  const [said, setSaid] = useState(""), [shown, setShown] = useState("");
  const copy = async () => {
    onTouch(); // from here on the address follows this recording
    const url = link();
    try { await navigator.clipboard.writeText(url); setSaid("Copied"); setShown(""); setTimeout(() => setSaid(""), 2500); } catch { setShown(url); }
  };
  return (
    <span className="copy-link">
      <button type="button" className="quiet" onClick={copy}>{said || "Copy link to this moment"}</button>
      <span className="sr" role="status">{said && "The link was copied."}</span>
      {shown && <input readOnly value={shown} aria-label="Link to this moment" autoFocus onFocus={(e) => e.currentTarget.select()} />}
    </span>
  );
}

/** Where a recording comes from, how fast it is shown, and a way to check it again. */
export function Origin({ name, speed, onTouch }: { name: string; speed: ReactNode; onTouch: () => void }) {
  const c = card(name);
  const [index, setIndex] = useState<Index>(), [report, setReport] = useState<{ method: string; checks: unknown[] }>();
  const [found, setFound] = useState<string[]>(), [problem, setProblem] = useState(""), [busy, setBusy] = useState(false);
  if (!c) return null;
  const load = () => { if (!index) account(name).then((a) => { setIndex(a.recording.index); setReport(a.report as typeof report); }, (e: Error) => setProblem(e.message)); };
  const check = async () => {
    setBusy(true); setProblem(""); setFound(undefined);
    try { setFound(await examine(name, read)); } catch (e) { setProblem((e as Error).message); }
    setBusy(false);
  };
  return (
    <div className="origin recorded">
      <p className="legend"><b>Recorded run</b>, {day(c.recordedAt)}, <code>{name}</code>, source <code>{c.revision}</code>. {speed}</p>
      <div className="origin-do">
        <CopyLink onTouch={onTouch} />
        <details onToggle={(e) => { if (e.currentTarget.open) load(); }}>
          <summary>About this recording</summary>
          {index && report && (
            <div className="origin-body">
              <dl>
                <div><dt>Run</dt><dd><code>{index.runId}</code>, {day(index.recordedAt)} at {time(index.recordedAt)}</dd></div>
                <div><dt>Go source</dt><dd><code>{index.revision}</code></dd></div>
                <div><dt>Workload</dt><dd>{index.manifest.id}, fixed before the run. sha256 <code>{index.manifest.sha256.slice(0, 16)}…</code></dd></div>
                <div><dt>Separate check</dt><dd>{verdicts[index.verdict] ?? index.verdict}. {report.checks.length} rules, {day(index.verifiedAt)} at {time(index.verifiedAt)}</dd></div>
                {index.stream && <div><dt>Seats at the end</dt><dd>After change {Number(index.stream.cursor).toLocaleString("en")}, sha256 <code>{index.stream.digest.slice(0, 16)}…</code>, computed by the database</dd></div>}
              </dl>
              <p><button type="button" className="quiet" onClick={check} disabled={busy}>{busy ? "Reading every file…" : "Check it again in this browser"}</button></p>
              <div role="status">{found && <><p className="origin-good">Nothing contradicts itself.</p><ul>{found.map((f) => <li key={f}>{f}</li>)}</ul></>}</div>
              <details className="origin-files"><summary>{index.files.length + 1} files to download</summary>
                <ul>{[{ path: "recording.json", bytes: c.bytes, sha256: c.sha256 }, ...index.files].map((f) => (
                  <li key={f.path}><a href={at(name, f.path)} download>{f.path}</a> <span>{kB(f.bytes)}</span> <code title={f.sha256}>{f.sha256.slice(0, 12)}…</code></li>))}</ul></details>
            </div>)}
        </details>
      </div>
      {problem && <p role="alert" className="problem">{problem}</p>}
    </div>
  );
}
