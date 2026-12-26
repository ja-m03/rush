"use client";
import { useEffect, useRef, useState } from "react";
import { useNear } from "@/lib/near";
import { type Case, label, type Moment, parseRecovery, type Recovery as Recorded, type Stored } from "@/lib/recovery";
import { day } from "@/lib/words";

const url = `${process.env.NEXT_PUBLIC_BASE_PATH ?? ""}/recordings/recovery.json`;
const seconds = (ms: number) => `${(ms / 1000).toFixed(ms < 9950 ? 2 : 1)} s`;
const seats: Record<string, string> = { AVAILABLE: "Available", HELD: "Held", PAYMENT_PENDING: "Payment pending", CONFIRMED: "Sold" };

function Detail({ of }: { of: Moment }) {
  const parts = [of.attempt && `attempt ${of.attempt}`, of.pid && `process ${of.pid}`].filter(Boolean).join(", ");
  if (!parts && !of.ref && !of.operation) return null;
  return <small>{parts}{parts && (of.ref || of.operation) ? " " : ""}{(of.ref ?? of.operation) && <code>{of.ref ?? of.operation}</code>}</small>;
}

function Compare({ before, after }: { before: Stored; after: Stored }) {
  const rows: [string, (s: Stored) => string[]][] = [
    ["Seat C-07", (s) => [seats[s.seat] ?? s.seat]],
    ["Order", (s) => [s.orderId ?? "none"]],
    ["Payment service did", (s) => (s.providerEffects.length ? s.providerEffects : ["nothing yet"])],
    ["Payments still open", (s) => [String(s.unfinishedJobs)]],
  ];
  return (
    <div className="scroll compare" role="region" aria-label="Stored before and after" tabIndex={0}>
      <table>
        <thead><tr><th>Stored</th><th>When it went wrong</th><th>At the end</th></tr></thead>
        <tbody>{rows.map(([name, read]) => (
          <tr key={name}><th scope="row">{name}</th>{[before, after].map((s, i) => <td key={i}>{read(s).map((v) => <code key={v}>{v}</code>)}</td>)}</tr>))}</tbody>
      </table>
    </div>
  );
}

function Story({ of, recorded }: { of: Case; recorded: Recorded }) {
  const facts = [
    ["Fault", recorded.means[of.how]],
    of.restartDelayMs !== undefined && ["Restart", `Process ${of.killedProcess} was replaced by process ${of.replacementProcess} after ${seconds(of.restartDelayMs)}`],
    of.operation && ["Payment key", of.operation],
    ["Order", of.orderId],
    ["Check", `Passed: 1 order, 1 seat. ${of.comparedRows} stored rows from before the fault were still the same.`],
    ["Run", of.run],
  ].filter(Boolean) as [string, string][];
  return (
    <article className="recovered" aria-labelledby="recovered-title">
      <p className={`how-made is-${of.how}`}>{label[of.how]}</p>
      <h3 id="recovered-title">{of.title}</h3>
      <p>{of.happens}</p>
      <ol className="moments">{of.timeline.map((m, i) => (
        <li key={i} className={m.mark && m.mark !== "start" ? "is-fault" : m.mark === "start" ? "is-start" : undefined}>
          <time>{seconds(m.atMs)}</time><span>{m.text}<Detail of={m} /></span>
        </li>))}</ol>
      {!!of.hiddenTimelineRows && <p className="legend">{of.hiddenTimelineRows} rows about the tries in between are left out here. They are in the gate’s evidence.</p>}
      <p className="outcome">{of.outcome}</p>
      <Compare before={of.before} after={of.after} />
      <dl>{facts.map(([k, v]) => <div key={k}><dt>{k}</dt><dd>{v}</dd></div>)}</dl>
    </article>
  );
}

export function Recovery() {
  const section = useRef<HTMLElement>(null), [near] = useNear(section);
  const [recorded, setRecorded] = useState<Recorded>();
  const [problem, setProblem] = useState("");
  const [chosen, setChosen] = useState(0);
  useEffect(() => {
    if (!near) return;
    fetch(url).then((r) => { if (!r.ok) throw new Error("The recording is missing from this copy of the site."); return r.json(); })
      .then((raw) => setRecorded(parseRecovery(raw))).catch((e: Error) => setProblem(e.message));
  }, [near]);
  return (
    <section ref={section} className="how" id="crash" aria-labelledby="crash-title">
      <h2 id="crash-title">When a program dies mid-sale</h2>
      <p>Taking a payment needs several programs, and any of them can stop at the worst moment. {recorded
        ? `In this test, real workers were killed at four different moments, with ${recorded.interrupted} payments in their hands. Every seat ended with one order, and nobody paid twice.` : ""}</p>
      {problem && <p role="alert" className="problem">{problem}</p>}
      {recorded && (
        <>
          <p className="legend recorded">{recorded.source === "fixture" ? "Illustrative fixture" : `Recorded run, ${day(recorded.recordedAt)}`}, {recorded.revision}. A dead worker’s job waited {recorded.settings.leaseMs / 1000} seconds here. The normal setting is {recorded.settings.defaultLeaseMs / 1000}.</p>
          <div className="faults">
            <fieldset>
              <legend>What goes wrong</legend>
              {recorded.cases.map((c, i) => (
                <label key={c.scenario}><input type="radio" name="fault" checked={i === chosen} onChange={() => setChosen(i)} /><span>{c.title}<small>{label[c.how]}</small></span></label>))}
            </fieldset>
            <Story of={recorded.cases[chosen]!} recorded={recorded} />
          </div>
          <p className="files"><a href={url}>All stories (JSON)</a></p>
        </>
      )}
    </section>
  );
}
