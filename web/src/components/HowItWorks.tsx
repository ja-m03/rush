import excerpts from "@/generated/excerpts.json";

function Excerpt({ of, title }: { of: { file: string; line: number; sql: string }; title: string }) {
  return (
    <figure>
      <figcaption><b>{title}</b><code>{of.file}:{of.line}</code></figcaption>
      <pre tabIndex={0} aria-label={title}><code>{of.sql}</code></pre>
    </figure>
  );
}

export function HowItWorks() {
  return (
    <div className="how" id="how">
      <h2>How it works</h2>
      <div className="two">
        <section>
          <h3>Without protection</h3>
          <p>The code reads the seat, decides, then writes. Between the read and the write another buyer can do the same. The write never asks whether the answer changed.</p>
          <Excerpt of={excerpts.unsafeRead} title="Look" />
          <Excerpt of={excerpts.unsafeWrite} title="Then write, unconditionally" />
          <p>The second update overwrites the first, so the seat table ends with one tidy owner. Two people still hold an order.</p>
        </section>
        <section>
          <h3>With protection</h3>
          <p>The claim locks the seat row first. A rival waits at that line until the first claim commits, then reads what is true now.</p>
          <Excerpt of={excerpts.lock} title="Take the row, or wait for it" />
          <Excerpt of={excerpts.guard} title="Write only if still available" />
          <p>If that code were wrong, the database would still refuse a second owner:</p>
          <Excerpt of={excerpts.rule} title="The rule underneath" />
        </section>
      </div>
      <section>
        <h3>Then the payment</h3>
        <p>The winner still has to pay, and a payment service can be slow, answer twice, or never answer. So checkout only stores the job and says “started”. A separate worker calls the payment provider, and the same key goes with every retry. When the approval is in, the order, the receipt and the sold seat are saved together.</p>
        <p>An approval that comes too late does not take the seat back from its new owner. The worker cancels that payment instead. If the reply gets lost on the way to the buyer, asking again with the same key gives the same order.</p>
      </section>
      <h2>What this does and does not show</h2>
      <ul className="limits">
        <li>In the unprotected run, a barrier makes both buyers finish looking before either may write. That forces the overlap every time. It does not invent it.</li>
        <li>Both runs end with orders, but only the protected one goes through a payment worker and a payment provider. Compare who got an order, not how fast.</li>
        <li>Everything ran on one computer. The times say nothing about a real ticket sale.</li>
        <li>The buyers, the event, the venue and the payments are invented. No card or bank detail exists anywhere in it.</li>
      </ul>
      <h2 id="run">Run it on your machine</h2>
      <p>The page you get locally races two real HTTP clients against the booking service each time you press the button.</p>
      <pre tabIndex={0} aria-label="Commands"><code>{"node scripts/rush.mjs bootstrap\nnode scripts/rush.mjs demo"}</code></pre>
    </div>
  );
}
