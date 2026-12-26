# Code tour

Ten stops, about twenty minutes. Each one is a place where an answer other than this would have been wrong. `node scripts/rush.mjs mutate "<name>"` breaks one of them on a copy, and the named test has to fail.

1. **How it goes wrong.** [`Race`](../experiments/baseline/baseline.go#L106) in the flawed version. Look for the write: it does not repeat the question that the read had answered.

2. **Who gets the seat.** [`Hold`](../internal/booking/commands.go#L28) collects the reasons to say no, [`lockSeats`](../internal/booking/commands.go#L282) waits for the row and only then reads the clock, [`claim`](../internal/booking/commands.go#L397) writes with a condition. The lock makes the condition unnecessary. It is there for the day on which somebody removes the lock.

3. **What holds without that code.** [`one_active_reservation_per_seat`](../db/migrations/0005_checkout.sql#L37) is an index that allows one living reservation for each seat. Right below it is the same for each buyer. [`TestRivalsQueueInsideTheDatabase`](../internal/httpapi/claims_test.go#L225) shows that the rivals really meet in the database.

4. **What time it is.** [`now`](../internal/booking/commands.go#L241) asks for `clock_timestamp()`. The usual `now()` of PostgreSQL is the time at which the transaction began, which may be before the deadline although the row came after it. [`TestF07BlockedRequestsJudgeTheDeadlineWhenTheyGetTheRow`](../internal/httpapi/lifecycle_test.go#L126) holds a request exactly there.

5. **The same request twice.** [`command`](../internal/booking/commands.go#L176) stores every answer with the change it describes. [`settled`](../internal/booking/commands.go#L215) gives it out again, or refuses if the key was used for something else.

6. **Paying without waiting.** [`start`](../internal/booking/checkout.go#L43) stores a job instead of calling somebody. [`Lease`](../internal/booking/jobs.go#L86) lends it to a worker for a while. [`ask`](../internal/worker/worker.go#L172) is what the next worker does after a crash: look first, and send only if nothing is recorded.

7. **An answer that comes too late.** [`apply`](../internal/booking/checkout.go#L175) asks whether the seat still belongs to this reservation, not whether it is waiting for a payment. Those are different questions once somebody else has the seat.

8. **Showing it to others.** [`Project`](../internal/events/project.go#L61) takes what is in the outbox instead of remembering how far it got. [`TestF22LowerEventCommitsAfterAHigherOne`](../internal/httpapi/stream_test.go#L197) commits number 8 before number 7. In the page, [`apply`](../web/src/lib/stream.ts#L88) skips what it has and stops at a gap. Live and recorded runs go through it.

9. **Who checks.** [`Complete`](../internal/verify/complete.go#L232) goes through eight promises and says for each what it rests on. An invariant it did not look at is "not checked", never "holds". [`Do`](../internal/model/machine.go#L135) is a second opinion on the rules, and [mutate.mjs](../scripts/mutate.mjs) a list of ways to break them.

10. **A change with a prediction.** [The prediction](../evidence/benchmarks/prediction.json) was written before the measurement. [`Join`](../internal/admission/admission.go#L102) is what changed, [the version before](../load/before/admission.go.txt) is still there for comparison, and [BENCHMARKS.md](BENCHMARKS.md) says which part of the prediction was wrong.

If there is time for one more: the [incident report](INCIDENT.md) follows one mistake from a failing test to one line, and says why the first repair was not enough.
