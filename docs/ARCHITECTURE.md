# How RUSH is built

Five programs and a page, with one database that decides. Each arrow that could fail has an answer below.

```mermaid
flowchart TB
  subgraph browser["Browser"]
    Page["The page<br/>one reducer for live and recorded runs"]
  end
  subgraph api["API program"]
    H["Booking, line, checkout"]
    Hub["Stream hub<br/>a short queue for each spectator"]
    Sw["Sweeper and dispatcher"]
  end
  subgraph wk["Worker program"]
    Pay["Payments"]
    Proj["Projector"]
    CB["Callback address"]
  end
  subgraph db["PostgreSQL: the only thing that decides"]
    Seats[("seats, reservations,<br/>commands, events")]
    Jobs[("jobs, orders,<br/>receipts")]
    Log[("numbered log")]
  end
  subgraph prov["Payment provider, synthetic"]
    PP["Own program, own database, own role"]
  end
  Redis[("Redis, optional<br/>counts who is ahead")]
  Ver["Checker<br/>read-only role, no booking code"]
  Har["Harness<br/>may end only its own worker"]

  Page -->|"1 hold, pay"| H
  H -->|"2 one transaction"| Seats
  H -->|"2 same transaction"| Jobs
  Sw --> Seats
  Pay -->|"3 lease"| Jobs
  Pay -->|"4 same key each time"| PP
  PP -.->|"5 signed callback"| CB
  CB --> Jobs
  Proj -->|"6 copies events"| Log
  Hub -->|"7 reads"| Log
  Hub -.->|"8 live stream"| Page
  H -.-> Redis
  Ver -.-> db
  Ver -.-> prov
  Har --> wk
```

A line is a request somebody waits for. A dotted line may be late, repeated or missing without harm to a sale.

## What each arrow promises, and what happens when it breaks

| | Promise | If it breaks |
| --- | --- | --- |
| 1 | A request with the same key gets the same answer, and has its effect once | The buyer sends it again. A key used for something else is refused with 409 |
| 2 | Seat, event, stored answer and payment job are saved together or not at all | The transaction disappears. There is no state "half booked" |
| 3 | A job is lent for 15 seconds, with a number that goes up each time | The next worker takes it. The old one can no longer report anything |
| 4 | The provider acts once for each key | No reply means "unknown", never "declined". The next attempt asks first what happened |
| 5 | An answer counts only with a valid signature, in any order, any number of times | The worker asks by itself |
| 6 | Every committed event gets into the log once, without gaps | Pages stand still until a worker is back. Sales go on |
| 7, 8 | A page notices a missing number and starts again from a fresh copy | Nobody who buys waits for somebody who watches |
| Redis | Only counts how many are ahead. The line itself is in PostgreSQL | PostgreSQL counts, more slowly when the line is long |
| PostgreSQL | Everything above | The service refuses and says why. After a restart the rows are the same. If its only disk is lost, the sales are lost |

## One claim, step by step

```mermaid
sequenceDiagram
  participant M as Mara
  participant J as Jonah
  participant P as PostgreSQL
  M->>P: lock the row of C-07
  J->>P: lock the row of C-07
  Note over J,P: Jonah waits for the row
  P-->>M: locked, version 0, free
  M->>P: read the clock, now and not earlier
  M->>P: write the hold, change the seat only if it is still free and version 0
  M->>P: write the event and the answer, commit
  P-->>J: locked, version 1, held
  J->>P: write the answer "taken", commit
```

Whoever gets the row first is the first. When a request was sent does not matter, and neither does the clock of any computer but the database's. All locks are taken in one order (buyer, ticket, seats, reservation), so nobody waits in a circle. The code is [`Hold`](../internal/booking/commands.go#L28), [`lockSeats`](../internal/booking/commands.go#L282) and [`claim`](../internal/booking/commands.go#L397). The rules that hold without any code are in [0005_checkout.sql](../db/migrations/0005_checkout.sql).

## Paying

Checkout saves "payment started" and a job in one transaction, and answers "started". A worker borrows the job, asks the provider, and saves order, receipt and sold seat in one transaction ([`Settle`](../internal/booking/checkout.go#L74)). Collecting the money is a job of its own. An approval that comes when the seat already belongs to somebody else is cancelled, and only the money goes back.

## The line

Joining gives everybody a number in one transaction, and people are called in that order. A turn has an end and is needed to claim a seat, not to keep one. A full line says that it is full and never that a seat is gone ([decision 9](decisions/0009-fair-waiting-room.md)).

## Watching

An event gets its number before its transaction is committed, so number 8 can be visible before number 7. A reader that remembers "seen up to 8" would lose 7. The projector therefore works through a list of what has not been shown yet, and gives out new numbers without gaps ([decision 11](decisions/0011-event-stream.md)).

## Checking

The checker reads with a role that may not write, and does not import the booking code. It replays each sale change by change, compares receipts with orders and payments with the provider's own database, and names every payment that is not settled. It says what it did not look at. Damaged evidence, a separate model and sabotaged programs show that it notices something ([decision 16](decisions/0016-checking-the-checker.md)).

The unprotected version from the first screen is a program of its own, with its own database and role. Nothing in the service imports it.

## Where things are

| Path | What it does |
| --- | --- |
| [internal/booking](../internal/booking/commands.go) | Claiming, cancelling, expiring and paying for seats, stored answers and events |
| [internal/admission](../internal/admission/admission.go) | The waiting room: tickets, turns, and the optional copy in Redis |
| [internal/events](../internal/events/project.go) | What spectators see: the numbered log, snapshots and the queues of the live stream |
| [internal/worker](../internal/worker/worker.go) | The payment worker, a separate program |
| [db/migrations](../db/migrations/0002_claims.sql) | Constraints that hold even if the Go code is wrong |
| [experiments/baseline](../experiments/baseline/baseline.go) | The flawed version, with its own database and role |
| [internal/verify](../internal/verify/ownership.go) | The second opinion, used by `cmd/verify` and the page |
| [internal/model](../internal/model/machine.go) | The reference model and the random sequences. Used by tests only |
| [internal/provider](../internal/provider/provider.go) | The synthetic payment service: separate program, database and role. No real money |
| [internal/payment](../internal/payment/payment.go) | Its client, where silence means "unknown" and never "declined" |
| [internal/race](../internal/race/race.go) | The HTTP clients that race, loopback only |
| [internal/audience](../internal/audience/run.go) | The simulated crowd, from a frozen input |
| [internal/drill](../internal/drill/scripts.go) | The six experiments: what the buyers do, and how the story is read from the evidence |
| [internal/harness](../internal/harness/harness.go) | The only program that ends a process, and only its own worker |
| [internal/recording](../internal/recording/check.go) | Writes a finished run as files, and checks such files with nothing but themselves |
| [internal/metrics](../internal/metrics/metrics.go) | What Prometheus can read, with a fixed number of series |
| [internal/pulse](../internal/pulse/trace.go) | The last ten minutes for the page, and the trace of one payment |
| [internal/httpapi](../internal/httpapi/server.go) | Endpoints, local control session, static page |
| [web](../web/src/lib/stream.ts) | The viewer. Its parts are in [components](../web/src/components/Room.tsx) |
| [contracts](../contracts/openapi.yaml) | APIs, recording schema and frozen inputs |
| [scripts](../scripts/rush.mjs) | The command runner. The gate of each phase is in [scripts/gates](../scripts/gates/p02.mjs) |
| [scripts/scenarios.mjs](../scripts/scenarios.mjs) | The 24 faults, each with a name, a trigger and a pass condition |
| [scripts/mutate.mjs](../scripts/mutate.mjs) | The sabotaged versions |
| [scripts/bench.mjs](../scripts/bench.mjs), [load](../load/rush.js) | Measure on throwaway stacks and keep every run |
| [scripts/release.mjs](../scripts/release.mjs) | The guard that reads the finished page before anybody else does |
| [deploy](../deploy/grafana/dashboards/rush.json) | Container image, dashboard and alerts |
| [docs/runbooks](runbooks/delayed-settlement.md) | What to do when payments are late or spectators are behind |

Disk use: about 2 GB in `.tools`, 0.5 GB in `web/node_modules`, and 0.2 GB in `.data`, which holds the databases. All three are git-ignored.
