import type { BuyerView, SeatLook } from "@/lib/playback";
import type { Buyer } from "@/lib/trace";
import { stamp, stepText } from "@/lib/words";
import { Said } from "./Said";

function Ticket({ view, look, seatId, name }: { view: BuyerView | undefined; look: SeatLook; seatId: string; name: string }) {
  if (view?.phase === "paying") return <p className="ticket is-pending"><b>Payment pending</b><span>{seatId} is kept for {name} until the payment is settled.</span></p>;
  if (view?.phase !== "told") return <p className="ticket-space">No answer yet</p>;
  if (view.outcome === "unavailable") return <p className="ticket is-refused"><b>Seat unavailable</b><span>Nothing was booked. {name} can pick another seat.</span></p>;
  if (view.outcome === "confirmed" || view.outcome === "held") {
    const order = view.outcome === "confirmed";
    return (
      <p className={`ticket is-${look === "disputed" ? "disputed" : "good"}`}>
        <b>{order ? "Order" : "Hold"} · {seatId}</b>
        <code>{view.ref}</code>
        {look === "disputed" && <em>Disputed</em>}
      </p>
    );
  }
  return <p className="ticket is-refused"><b>No clear answer</b><span>The outcome is unknown. It does not count as a loss.</span></p>;
}

export function Lane({ buyer, view, look, seatId, latest }: {
  buyer: Buyer; view: BuyerView | undefined; look: SeatLook; seatId: string; latest: number;
}) {
  return (
    <section className="lane" aria-label={`${buyer.name}, buyer ${buyer.alias}`}>
      <h2><span className={`chip chip-${buyer.alias.toLowerCase()}`} aria-hidden="true">{buyer.alias}</span>{buyer.name}</h2>
      <ol>
        {view?.steps.map((step) => (
          <li key={step.seq} className={step.seq === latest ? "is-latest" : undefined}>
            <time>{stamp(step.atUs)}</time>
            <span><Said>{stepText(step, seatId)}</Said></span>
          </li>
        ))}
        {!view?.steps.length && <li className="is-waiting">Waiting to start</li>}
      </ol>
      <Ticket view={view} look={look} seatId={seatId} name={buyer.name} />
    </section>
  );
}
