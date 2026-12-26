# RUSH

Two buyers try to book the same seat. Watch the race, interrupt a checkout, and see which order survives.

[![A recorded race: without protection both buyers get an order for seat C-07, with protection one of them waits and is refused](docs/images/film-race.png)](docs/DEMO.md)

Go · PostgreSQL · TypeScript · Next.js · Playwright · Docker · Prometheus and Grafana

[![The checks on GitHub](https://github.com/ja-m03/rush/actions/workflows/check.yml/badge.svg)](https://github.com/ja-m03/rush/actions/workflows/check.yml)

**One result, with its limits.** On 25 December 2026, 10,000 simulated buyers went after 1,000 seats within 30 seconds, all on one Windows computer. Every seat was sold once. A separate program compared the story of each buyer with the database and found no difference ([run](evidence/benchmarks/runs/20261226T020803-crowd-release-after)). The buyers are programs and the payments are synthetic.

## Run it

Windows x64, with Node 22 or newer:

```powershell
node scripts/rush.mjs bootstrap
```

```powershell
node scripts/rush.mjs demo
```

Then open http://127.0.0.1:8090 and press **Watch the race**. The first command puts pinned copies of Go, PostgreSQL, GCC and Redis into `.tools` and installs nothing on the system. `node scripts/rush.mjs down` stops everything and keeps the data. There is no public address yet.

Only the recorded page, without any service: `node scripts/rush.mjs replay`. With Docker: `node scripts/rush.mjs demo --docker`.

## What was tried, and what happened

| Tried | What happened | Look at |
| --- | --- | --- |
| Two buyers, a check and then a write | Both got an order for C-07. The seat table looked fine | [recording](evidence/recordings/duel-baseline) |
| The same two against the protected version | One order, one payment, one clear refusal | [recording](evidence/recordings/duel-protected) |
| 100 buyers for one seat, ten times | One winner and 99 refusals each time | [gate P02](evidence/gates/p02.json) |
| The payment worker killed right after it took the money | The next one found that payment and finished it. Paid once, one order | [stories](evidence/recovery/stories.txt) |
| An approval that arrives after the seat went to somebody else | The payment is cancelled, the new owner keeps the seat | [timeline](evidence/payments/late-approval.txt) |
| 24 faults, each caused on purpose | All end as they should | [matrix](evidence/scenarios/matrix.json) |
| The protection removed, one piece at a time | 107 of 107 broken versions were caught by a test | [all results](docs/EVIDENCE.md) |

[docs/EVIDENCE.md](docs/EVIDENCE.md) has every result with its file.

## Why a seat count does not notice

The first version checks the seat, then writes. Mara and Jonah are both sent off in the same moment. These are the times of one real run:

| Time | What happened |
| --- | --- |
| 5.9 ms | Both ask for C-07. Both are told that it is free |
| 6.0 ms | Both write their order. Neither looks again |
| 21.2 ms | Jonah is told: confirmed |
| 21.9 ms | Mara is told: confirmed |
| afterwards | The table has one row for the seat, with one owner. 1 of 1 seats occupied |

The second write replaced the first owner, so the table shows one sale. Only the receipts show two. That is why RUSH counts orders and payments, not seats, and why the program that does so shares no code with the booking. The whole story, and one about a mistake nobody had planned, is in the [incident report](docs/INCIDENT.md).

**The most interesting trade-off.** Buyers of one seat queue for its row in the database. That costs time when many want the same seat, and it buys an order that every program agrees on, also after a crash. Paying is the opposite: nobody may wait for a slow payment service while holding that row. So "please pay" is stored in the same transaction, and a separate worker does it, as often as necessary and with the same number each time. The price is that a buyer is told "started" and not "sold" ([decision 7](docs/decisions/0007-durable-checkout.md)).

## How it fits together

```mermaid
flowchart LR
  B[Buyers] -->|hold, pay| A[Booking API]
  subgraph D[PostgreSQL]
    T["One transaction<br/>seat row locked, clock read,<br/>guarded write, event, stored answer"]
    J["Stored jobs"]
    L["Numbered log"]
  end
  A --> T
  T -->|same commit| J
  W[Payment worker] -->|leases a job| J
  W -->|same key on every retry| P["Payment provider<br/>synthetic, own database"]
  P -.->|signed callback| W
  W -->|copies events| L
  L --> A
  A -.->|live stream, may fall behind| S[Spectators]
  V["Checker<br/>may only read, shares no booking code"] -.-> D
  V -.-> P
```

If all code around it were wrong, the database would still refuse a second owner. [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) explains each arrow and what happens when it breaks.

## What it looks like

**A full house.** 1,500 buyers, 1,000 seats, four times as fast as it was. Every point is a seat of a recorded sale, and each one can tell its story.

![The recorded sale fills the venue: seats are held, paid for and sold, with the story of seat C-07 beside them](docs/images/film-venue.png)

| | |
| --- | --- |
| **Kill the payment worker.** Every step, every promise, and the programs that took part | **Find the late payment.** From a chart to its trace to its seat |
| ![The payment worker is killed: every step, every promise, and the programs that took part](docs/images/drills-1440.png) | ![Every payment of a crowd as a dot, one of them opened: where its time went, and its seat](docs/images/operations-1440.png) |
| **Take the tour.** Four recorded runs in about a minute | **On a dashboard.** The same numbers in Grafana |
| ![The last stop of the tour: the largest recorded sale, its numbers, and how to repeat it](docs/images/tour-4-1440.png) | ![The Grafana dashboard with the numbers of a live sale](docs/images/grafana.png) |

[More pictures, also of the phone](docs/GALLERY.md). All of them were taken from the running program, none was drawn.

## How much it serves

With 10,000 scheduled buyers, about 3,000 were under way at the busiest moment, with at most 64 requests at once. Joining the line was the slowest step, so one thing was changed there, with a prediction written down first. Joining alone became about 40% faster, as predicted. In a whole crowd it did not become faster at all, and that prediction was wrong: the wait had only moved. The surprise was that 5,000 buyers are harder on the database than 10,000. [docs/BENCHMARKS.md](docs/BENCHMARKS.md) has every run and the reasons.

## If you have twenty minutes

| Question | Where |
| --- | --- |
| Where is it decided who gets the seat? | [`claim`](internal/booking/commands.go#L397), under the lock taken by [`lockSeats`](internal/booking/commands.go#L282) |
| What if that code were wrong? | [`one_active_reservation_per_seat`](db/migrations/0005_checkout.sql#L37) |
| What if time runs out while a request waits? | [`TestF07BlockedRequestsJudgeTheDeadlineWhenTheyGetTheRow`](internal/httpapi/lifecycle_test.go#L126) |
| How does a payment survive a dead worker? | [`Lease`](internal/booking/jobs.go#L86), and [`ask`](internal/worker/worker.go#L172) for what the next one does |
| Who checks, and who checks the checker? | [`Complete`](internal/verify/complete.go#L232), and [23 kinds of damage](evidence/verification/corruption.json) |
| How does the page play a recording? | [`apply`](web/src/lib/stream.ts#L88), one function for live and recorded |
| What exactly was sent in the benchmark? | [the input](contracts/manifests/release.json) and [the prediction](evidence/benchmarks/prediction.json) |
| Did anything go wrong by itself? | [incident report](docs/INCIDENT.md) and [journal](docs/ENGINEERING_JOURNAL.md) |

The [code tour](docs/CODE_TOUR.md) walks through all of it in order. The reasons, with what was given up, are in 19 short [decisions](docs/decisions).

## What it does not show

One computer, one database, synthetic payments, no real customers. If PostgreSQL's only disk is lost, the sales are lost with it. Nobody has tried the page on a real phone, with a real screen reader or in a real Safari. The full list is in [docs/LIMITS.md](docs/LIMITS.md).

## More commands

`doctor` looks whether everything is ready. `duel` runs both races as text, `verify <run>` checks one, `drill worker-restart` kills a worker in a sale, `faults` causes all 24 faults, `test` and `integration` run the tests, `mutate` breaks the code on purpose, `bench` measures for a minute, `site` packs the page for another host, and `release-check` judges it. `node scripts/rush.mjs help` lists all of them. With `make` they have the same names.

[Demo in 60 seconds, and in five minutes](docs/DEMO.md) · [Study sheet](docs/STUDY.md) · [Release candidate](docs/RELEASE.md) · [What AI did here](AI_USAGE.md) · [State of the build](docs/BUILD_STATE.md)
