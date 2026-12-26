# 5. One lock order and one clock reading for ending a hold

**Context.** Four things can end or replace a hold: its owner, a rival's claim, the owner's next claim, and the background sweeper. They must agree on whether the deadline has passed, and must not wait for each other in a circle.

**Lock order.**

1. The buyer, as an advisory lock held until the transaction ends. It covers all of that buyer's idempotency keys and their one-hold limit.
2. Seat rows, sorted by seat ID.
3. Reservation rows, changed only by whoever holds the seat's lock.

A claim can need two seats. If Mara's overdue hold is on C-07 and she now wants C-08, both rows change. Jonah may want the reverse at the same moment. Sorting makes both of them ask for C-07 first, so one waits and neither deadlocks. The buyer lock keeps the answer to "which other seat?" true until the rows are locked. The sweeper has no buyer. It takes one seat per transaction, so it cannot complete a circle.

**Clock.** Each path reads `clock_timestamp()` once, after its last seat lock, and uses that value for every decision and event. A hold is live while now is before `expires_at`. At that exact time it has expired. `now()` would report when the transaction began, which can be before a long wait.

**Who closes an overdue hold.** Whoever locks the seat next, all through the same function. The sweeper runs every second inside the API, and booking does not depend on it. It only frees seats nobody asks for. Its first query says where to look. The decision is made again under the lock.

**Alternatives.** Locking only the wanted seat and letting the unique index refuse would keep a buyer blocked by a hold that has already ended. Locking in the order asked for deadlocks. A sweeper using `SKIP LOCKED` would not stall on a busy seat, but the current wait is limited to five seconds and is simpler to reason about.

**Evidence.** [The measured expiry race](../../evidence/expiry-race/timeline.txt): two requests start before the deadline, get the row after it, and are both judged by the later time. `rush mutate` breaks each rule in turn. Sorting removed: server errors from the swap test. `now()` used: the late cancellation succeeds. The [P04 gate](../../evidence/gates/p04.json) lists all six.

**Cost.** One buyer's own requests run one at a time. A claim makes up to two more small queries than in P02. A stored seat can read HELD for about a second after its deadline.

**Reconsider when** a buyer may hold several seats, or sweeping needs to run without an API process.
