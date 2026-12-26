# 2. Lock the seat row, and let constraints back it up

**Context.** Rivals for one seat must be ordered by something durable that every process shares.

**Decision.** READ COMMITTED with `SELECT ... FOR UPDATE` on the seat row. Read `clock_timestamp()` only after the lock is held. The update repeats the state and version guard. Partial unique indexes allow one active reservation per seat and per buyer. The lock order is in [decision 5](0005-ending-a-hold.md).

**Alternatives.** A conditional `UPDATE ... RETURNING` saves a round trip, but the loser learns less and expiry needs the row anyway. SERIALIZABLE moves the conflict to commit time and needs retries. An application mutex fails with a second process.

**Evidence.** `TestRivalsQueueInsideTheDatabase` sees 16 claims blocked on one row. With the lock removed (`rush mutate`), the unique index still prevented a second hold, but losers got a server error, not a clean refusal.

**Cost.** Claims for one hot seat run one at a time, and each waiter occupies a pooled connection. P16 should measure this.

**Reconsider when** waiting claims for one seat starve buyers of other seats.
