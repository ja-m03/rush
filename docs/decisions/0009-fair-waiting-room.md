# 9. A numbered line in PostgreSQL, with an optional copy in Redis

**Context.** When more people arrive than there are seats, somebody has to decide who may try first, and to say no to a crowd without falling over. That must not weaken the seat rules, and it must not hide database races from the collision tests.

**The rule.** People are called strictly in ticket order. A ticket number is given in the transaction that joins the line, and the first number is 1. Nothing a client sends changes it.

**Ties.** Joining updates one row, the run's queue row. When two people join at the same moment, whoever gets that row lock first has the lower number. PostgreSQL decides this and records it. Being fast enough to arrive first is the network's business. From the ticket on, it no longer matters.

**Decision.**

- **PostgreSQL holds the line.** Tickets, grants and limits are rows. The `admission_grants` table is only ever added to, and a ticket can appear in it once.
- **A grant is time to shop.** It ends with an order, by leaving, at its deadline, or when the last seat is sold. At the exact deadline it is over. Losing a seat to somebody else does not end it.
- **A grant is needed to claim a seat, and for nothing else.** A hold, a payment or an order never ends because a grant did. Claims check it twice: before waiting for the seat, and against the clock once the seat is theirs to decide. A database trigger refuses a claim without a good grant even if the Go code forgets.
- **Somebody who walks away** costs one place until the grant runs out. Coming back means a new ticket at the end.
- **After the last seat** everybody in the line is told `SOLD_OUT`. That happens only when every seat is confirmed. A held seat may still come back.
- **One dispatcher per line at a time.** It runs in the API process every 50 ms and keeps nothing in memory. Several may run, because the queue row makes them take turns.
- **Two different refusals.** `QUEUE_FULL` means the line has reached its limit. `INTAKE_BUSY` means too many requests at once. Both are 429 with `Retry-After`, and neither says anything about seats. Joining may use 4 database connections and asking for one's place another 4, so 8 of the 16 stay free for buying.
- **No waiting time is shown.** The number of people ahead is a fact. A time would be a guess.

A run without a waiting room lets everybody claim at once. The collision tests use such runs, so no queue hides their races.

**Redis.** It holds a copy of the waiting tickets and answers one question: how many are ahead of me? The state of a ticket and every grant come from PostgreSQL. The copy follows about 50 ms behind, so it can say too many are ahead, never too few. Each copy knows which version of the line it stands for. A missing copy is rebuilt from PostgreSQL, and until then PostgreSQL answers.

[Measured](../../evidence/position-cache/measurement.txt) over HTTP on one machine:

| People waiting | With Redis | PostgreSQL only |
| --- | --- | --- |
| 100 | 5,136 requests/s, p95 3.7 ms | 5,108 requests/s, p95 3.7 ms |
| 1,000 | 5,064 requests/s, p95 3.7 ms | 4,610 requests/s, p95 4.0 ms |
| 10,000 | 4,892 requests/s, p95 3.7 ms | 1,722 requests/s, p95 11.3 ms |

So Redis is optional. For a line of a hundred the gain is small, between 1% and 11% in our runs. For ten thousand it is worth running, because PostgreSQL counts everybody in front on each request. `/health/ready` reports the cache as `not_configured`, `ok`, `rebuilding` or `unavailable`, and stays ready in all four cases.

**Alternatives.** A line kept in Redis would be faster to join, but losing Redis would lose people's places. Sorting by arrival time leaves ties open and trusts clocks. A lottery is fair in another way and protects against fast scripts, but nobody can see their place. A database sequence leaves gaps and does not follow commit order.

**Cost.** Everybody who joins the same run takes turns on one row. Every request about a place still reads one ticket from PostgreSQL, even with Redis.

**Limits.** The order is fair between tickets, not between people: somebody with two accounts gets two tickets. Somebody who is still paying when their turn ends has a lapsed ticket and keeps the seat. A person whose claim is being decided at the moment the grant ends keeps their place until it is decided. On Windows the pinned Redis is a [community build](https://github.com/redis-windows/redis-windows), checked by its hash, because Redis publishes none for Windows.

**Reconsider when** one row can no longer take everybody who joins, or when lines get long and people ask often. Pushing changes to the browser would then replace asking.
