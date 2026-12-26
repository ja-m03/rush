# 7. Checkout as a stored job, and late approvals that cost nobody a seat

**Context.** After winning a seat, a buyer has to pay through a service that can be slow, silent, repetitive or late ([decision 6](0006-payment-provider.md)). A sale must survive any program stopping in between. A retry must never charge twice, and a late approval must never take a seat from its next owner.

**Decision.** Checkout does not call the provider. In one transaction it moves the seat to `PAYMENT_PENDING`, freezes the price, sets a payment deadline and stores a job. Then it answers 202. A separate worker does the rest.

- **One payment key per intent.** The key is `<checkout>:authorize`, `:capture` or `:void`. It is stored before the first call and never changes, so every retry reaches the same operation. Retries look the operation up first and send again only if nothing is recorded.
- **Leases with a counter.** A worker takes a job for 15 seconds. Each takeover raises a number, and a worker with an older number is ignored. No transaction stays open while the provider is asked.
- **One way in for answers.** Replies, lookups and callbacks all go through [`Settle`](../../internal/booking/checkout.go). The first final answer for a key counts. A repeated or outdated one changes nothing. A contradicting one is refused and logged.
- **The sale is one commit.** Order, receipt, sold seat, history and the capture job appear together or not at all.
- **A late approval is given back.** An approval counts only if the seat still belongs to that reservation and its deadline has not passed, judged after the row is locked. Otherwise the worker voids the payment and leaves the seat alone.
- **Silence is never a refusal.** After 12 attempts a job stops and shows as `unresolved`. `rush reconcile <run>` gives it 12 more under the same keys. The seat is not kept for it: the payment deadline still applies.

**Callbacks.** The provider signs each one (HMAC-SHA256) and repeats it until it is acknowledged. The worker receives them on its own loopback port, so the public API has no address that can say "paid".

**The second opinion.** `verify` now reads both databases with a read-only role. Every order needs exactly one captured payment, and every capture needs an order. An approval without a sale has to be voided.

**Alternatives.** Calling the provider inside the request ties the buyer's connection to the payment, and a crash loses it. A message broker would add a second system that has to agree with the database, when a table commits together with the seat. Extending the deadline for a slow approval would keep the seat from others for as long as the provider likes.

**Evidence.** [Gate P06](../../evidence/gates/p06.json) runs all programs as separate processes. Read the measured order of events for [a late approval](../../evidence/payments/late-approval.txt) and [a declined seat sold to the next buyer](../../evidence/payments/declined-then-sold.txt).

**Cost.** The buyer has to ask for the result, because 202 means "started". The worker polls every 100 ms. The seat is sold when the approval is in, before the money is captured. If a capture were refused, the run would show as unresolved and need a person.

**Limits.** Recovery after a killed worker is tested separately, see [decision 8](0008-proving-recovery.md). The two databases are read one after the other, so `verify` can call a run incomplete while a payment is still settling.

**Reconsider when** there is more than one kind of job, or enough traffic that polling a table costs more than a queue.
