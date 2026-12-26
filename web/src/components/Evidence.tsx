"use client";
import { useEffect, useRef } from "react";
import type { Run } from "@/lib/trace";
import { day, ms, stamp, time } from "@/lib/words";

export interface Links { trace: string; report: string }

export function Evidence({ run, live, links, onClose }: { run: Run; live: boolean; links: Links; onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  // showModal traps focus, closes on Escape and returns focus to the opener.
  useEffect(() => { dialog.current?.showModal(); }, []);
  const { trace, report } = run;
  const name = (id: string) => trace.buyers.find((b) => b.buyerId === id)?.name ?? id;
  const facts: [string, string][] = [
    ["Mode", live ? "Local live, measured on this machine just now" : `Recorded run, ${day(trace.recordedAt)} at ${time(trace.recordedAt)}`],
    ["Run", trace.runId],
    ["Go source", trace.revision],
    ["Inputs", `${trace.manifest.id}, sha256 ${trace.manifest.sha256.slice(0, 16)}…`],
    ["Timing", trace.timing.description],
    ["Clocks", trace.timing.clockErrorUs ? `Database times are aligned to the clients within ${ms(trace.timing.clockErrorUs)}` : "One client clock throughout"],
    ["Machine", `${trace.environment.topology}. ${trace.environment.os}, ${trace.environment.logicalCpus} logical CPUs, PostgreSQL ${trace.environment.postgresql}`],
  ];
  return (
    <dialog ref={dialog} className="evidence" aria-labelledby="evidence-title" onClose={onClose}
      onClick={(e) => { if (e.target === dialog.current) dialog.current.close(); }}>
      <div className="evidence-body">
        <header>
          <h2 id="evidence-title">Evidence for {trace.seatId}</h2>
          <button type="button" className="quiet" onClick={() => dialog.current?.close()}>Close</button>
        </header>

        <h3>What each buyer was told</h3>
        <div className="scroll" role="region" aria-label="Replies table" tabIndex={0}>
          <table>
            <thead><tr>{["Buyer", "Answer", "Order", "Asked", "Answered", "Database session"].map((h) => <th key={h} scope="col">{h}</th>)}</tr></thead>
            <tbody>{trace.replies.map((r) => (
              <tr key={r.buyerId}>
                <td>{name(r.buyerId)}</td><td>{r.code ?? r.status}</td><td><code>{r.ref ?? "none"}</code></td>
                <td><code>{stamp(r.sentUs)}</code></td><td><code>{stamp(r.receivedUs)}</code></td><td><code>{r.backendPid}</code></td>
              </tr>))}</tbody>
          </table>
        </div>
        <p>The seat row at the end: {trace.final.seatState.toLowerCase()} for {name(trace.final.holderBuyerId ?? "")}, version {trace.final.seatVersion}.
          {report.verdict === "OVERSOLD" && " It remembers only the last write, which is why the other order would go unnoticed."}</p>

        <h3>What the separate check found</h3>
        <ul className="checks">{report.checks.map((c) => (
          <li key={c.id} className={c.ok ? "is-ok" : "is-failed"}>
            <b>{c.ok ? "Pass" : "Fail"}</b><span>{c.label}</span><small>{c.detail}</small>
          </li>))}</ul>
        <p>Method: {report.method}. The checker imports neither booking path.</p>

        <h3>Where it came from</h3>
        <dl>{facts.map(([k, v]) => <div key={k}><dt>{k}</dt><dd>{v}</dd></div>)}</dl>
        <p className="files"><a href={links.trace}>{live ? "Recording and check (JSON)" : "Recording (JSON)"}</a>{!live && <a href={links.report}>Check (JSON)</a>}</p>
      </div>
    </dialog>
  );
}
