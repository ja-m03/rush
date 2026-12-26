import type { Frame } from "@/lib/playback";
import type { Run } from "@/lib/trace";

export function Verdict({ run, frame, onEvidence }: { run: Run | undefined; frame: Frame | undefined; onEvidence: () => void }) {
  if (!run || !frame?.finished) return (
    <section className="verdict" aria-label="Separate check">
      <h2>Separate check</h2>
      <p>The verdict appears when the race ends.</p>
    </section>
  );
  const { report } = run;
  const sold = report.verdict === "OVERSOLD", passed = report.verdict === "ONE_WINNER";
  return (
    <section className={`verdict ${passed ? "is-good" : "is-bad"}`} aria-label="Separate check">
      <h2>
        <svg viewBox="0 0 20 20" aria-hidden="true"><path d={passed ? "M4 10.5l4 4 8-9" : "M5 5l10 10M15 5L5 15"} /></svg>
        {sold ? `Oversold: ${report.distinctRefs} orders, 1 seat` : passed ? "Passed: 1 order, 1 seat" : "Incomplete evidence"}
      </h2>
      {sold && <p>Counting occupied seats misses it: “{report.seatCountAlone}”. Only the receipts show both orders.</p>}
      {passed && <p>A read-only database role found one owner.{report.payments && ` The payment provider’s own records show ${report.payments.captures === 1 ? "one captured payment" : `${report.payments.captures} captured payments`}. No real money moved.`}</p>}
      {!sold && !passed && <p>{report.checks.find((c) => !c.ok)?.detail}</p>}
      <button type="button" className="quiet" onClick={onEvidence}>Inspect the evidence</button>
    </section>
  );
}
