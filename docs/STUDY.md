# Study sheet

For the owner, before an interview. Say your answer out loud first, then open the suggested one. If yours is different and you can show it in the code, yours may be the better one.

Each question ends with a change you can try. It is made on a copy, a named test has to fail, and your files stay as they are:

```powershell
node scripts/rush.mjs mutate "no lock on the seat row"
```

To do it by hand, make the change yourself, run `node scripts/rush.mjs integration`, and undo it.

### 1. Two people saw the same seat available. Where exactly was it decided? What would still protect you without that code?

<details><summary>Suggested answer</summary>

At the row of the seat, in the database. [`lockSeats`](../internal/booking/commands.go#L282) waits for the row, reads it again and only then looks at the clock. What the two saw before does not matter. [`claim`](../internal/booking/commands.go#L397) writes only if the seat is still free. Without all of it, [`one_active_reservation_per_seat`](../db/migrations/0005_checkout.sql#L37) refuses a second living reservation.

**In a real run:** [the protected race](../evidence/recordings/duel-protected/explanation.txt). One buyer waits for the row that the other one holds.

**Try it:** `mutate "no lock on the seat row"` takes `FOR UPDATE` away. *Predict first: will the seat be sold twice?* It will not. The index refuses the second one, and the loser gets a server error instead of a clear answer. So the index protects the seat, and the lock makes the answer a good one.
</details>

### 2. A request gets no reply. What do you need before you call it failed? And what if the same key comes with another request?

<details><summary>Suggested answer</summary>

You need an answer from whoever keeps the record, not a guess from the silence. Send the same request with the same key: [`command`](../internal/booking/commands.go#L176) stores each answer together with the change it describes, and [`settled`](../internal/booking/commands.go#L215) gives it out again. The same key with another seat is refused with 409 `IDEMPOTENCY_KEY_REUSED`, and nothing changes ([`TestF05KeyReuseWithAnotherSeatIsRefused`](../internal/httpapi/claims_test.go#L306)).

**In a real run:** the experiment [lost-reply](../evidence/recordings/drills/lost-reply/explanation.txt).

**Try it:** `mutate "stored answers are ignored"`. The second identical request is then worked on again.
</details>

### 3. The provider took the money and the worker died. What happens? Follow the number of the operation.

<details><summary>Suggested answer</summary>

The number is `<checkout>:capture`. It was stored as a job in the same transaction as the order, so it exists whether or not a worker lives. When the loan of 15 seconds is over, [`Lease`](../internal/booking/jobs.go#L86) gives the job to the next worker. [`ask`](../internal/worker/worker.go#L172) sees that it is not the first attempt, looks the number up at the provider, finds the payment and writes down the result. Nothing is sent twice. If it were, the provider would recognize the number.

**In a real run:** the first story in [stories.txt](../evidence/recovery/stories.txt), with process numbers.

**Try it:** `mutate "every retry gets a new payment key"`. *Predict which number will be wrong.*
</details>

### 4. A request began before the deadline and still lost. Why?

<details><summary>Suggested answer</summary>

It waited for the row. What counts is when it got the seat, because only then is it known what is true. [`now`](../internal/booking/commands.go#L241) asks for `clock_timestamp()` after the lock. `now()` in PostgreSQL would be the time at which the transaction began. At exactly the deadline, the deadline wins ([`overdue`](../internal/booking/commands.go#L260)).

**In a real run:** [timeline.txt](../evidence/expiry-race/timeline.txt). Both requests are sent before the deadline and decided after it.

**Try it:** `mutate "expiry judged by when the transaction began"`.
</details>

### 5. How can a page show one occupied seat although two people have tickets? Show both.

<details><summary>Suggested answer</summary>

The seat is one row with one owner. The second write replaced the first, so counting rows gives one. Each buyer was told "confirmed" with an order number of their own, and those are in [receipts.json](../evidence/recordings/duel-baseline/receipts.json). The checker compares order numbers with what each buyer was told, not seats with seats.

**In a real run:** `node scripts/rush.mjs duel` prints both numbers.

**Try it:** `mutate "an order without a receipt goes unnoticed"` makes the check of recordings believe an order number that no receipt has.
</details>

### 6. Can a late answer from the provider take the seat away from its new owner?

<details><summary>Suggested answer</summary>

No. [`apply`](../internal/booking/checkout.go#L175) asks whether the seat still belongs to the reservation that this payment was for. If not, it stores a job that cancels the approval and does not touch the seat. "Is the seat waiting for a payment?" would be the wrong question, because the new owner may be paying right now.

**In a real run:** [late-approval.txt](../evidence/payments/late-approval.txt).

**Try it:** `mutate "a late approval takes the seat anyway"`. It removes the comparison with the reservation. *Predict at which stage of the new sale it does harm.*
</details>

### 7. Which promise survives without Redis? Which one cannot survive without the only disk of PostgreSQL?

<details><summary>Suggested answer</summary>

Without Redis, all of them. It only counts how many people are ahead. The line, the turns and the seats are in PostgreSQL, which then also counts, more slowly ([measurement](../evidence/position-cache/measurement.txt)). Without the disk of PostgreSQL, none. A committed sale survives a crash of the program or of the computer, and that was tried. It does not survive the loss of the only copy. That would need a second server that confirms each commit, and it is not built.

**In a real run:** [gate P08](../evidence/gates/p08.json) kills Redis under a line, [gate P07](../evidence/gates/p07.json) ends the database and compares every row.

**Try it:** `mutate "the copy forgets who has left"`. Positions become wrong, and no seat does.
</details>

### 8. Why can a rising event number miss a change that was saved?

<details><summary>Suggested answer</summary>

The number is given out before the commit. Transaction 7 waits for a row while 8 finishes. A reader that comes in between sees 8, remembers it, and never looks for 7 again. [`Project`](../internal/events/project.go#L61) works through a list of what has not been shown yet, and gives out new numbers without gaps.

**In a real run:** [`TestF22LowerEventCommitsAfterAHigherOne`](../internal/httpapi/stream_test.go#L197) makes exactly this order with the real service. `node scripts/rush.mjs faults F22` runs it.

**Try it:** `mutate "the projector remembers how far it got"`.
</details>

### 9. How many requests were open at the busiest moment? Where does it say that 10,000 buyers are not 10,000 at once?

<details><summary>Suggested answer</summary>

64, because the generator opens 64 connections. About 3,000 buyers were under way. The others had not come yet or were done. The table in [BENCHMARKS.md](BENCHMARKS.md) has "most requests in flight" and "most buyers under way" in rows of their own. Requests also waited inside the generator, and that wait is shown separately. With a connection for each visitor the peak would be higher.

**In a real run:** [run.json](../evidence/benchmarks/runs/20261226T020803-crowd-release-after/run.json).

**Try it:** `mutate "dropped buyers are not mentioned"`. Then the sum of all endings no longer reaches the number that was planned.
</details>

### 10. Which experiment changed your design? With ten times the traffic, what would you look at first?

<details><summary>Suggested answer</summary>

Two did. Making new plans for every query came from a sale that lasted longer than the ones before ([incident report](INCIDENT.md#2-the-log-that-fell-behind)). And joining the line no longer counts everybody in front, which had been the slowest step ([decision 17](decisions/0017-measure-then-change-one-thing.md)). The second did not help a whole crowd, against the prediction.

With ten times the traffic: the one row that everybody passes who joins. It stays locked while messages go back and forth and the commit reaches the disk. That is measured. After that, how often waiting buyers ask, because with 5,000 buyers those questions took the processors that the payments needed. Why that happened is an explanation and not yet a proof.

**In a real run:** [the prediction](../evidence/benchmarks/prediction.json), and the table that says "wrong".

**Try it:** `mutate "a newcomer is counted as standing in front of themselves"`.
</details>

### 11. What did the AI write, how was it checked, and what can you change yourself?

There is no suggested answer. [AI_USAGE.md](../AI_USAGE.md) says what is known: Claude Code wrote the code, the tests and these documents from the owner's plan, and ran the checks. What you have read, changed, rejected and understood is yours to say, and an interviewer will ask for an example. The changes above are a way to get one.

## Questions that are likely to hurt

- *"Your slowest step was one locked row. Why not a queue such as Kafka?"* The numbers in the line have to be given out in one order by somebody. A queue would move that place, not remove it, and add a second system that can disagree with the first.
- *"You tested on one computer. What does it prove?"* That the rules hold when programs die and requests collide. It proves nothing about how much a server can take, and the documents say so.
- *"Your checker was written by the same author. Why believe it?"* It shares no code with the booking, a third program compares order numbers without knowing either, and 23 kinds of damage are given to it on purpose. A mistake in the understanding of the rules could still be in both.
- *"An AI wrote this. What do you know about it?"* See question 11. This is the one to prepare.

## A line for a résumé

From [measured runs](BENCHMARKS.md), to be used only if you can explain each part:

> Built a Go and PostgreSQL booking simulator with AI assistance. Across three local runs with 10,000 started buyer journeys and 1,000 seats each, every seat was sold once. Verified that a sale keeps one order and one captured payment after its payment worker was killed at four different moments, using a separate read-only checker and the payment provider's own records.
