# RUSH

Two buyers click on the same seat at the same moment, and only one of them can have it. RUSH is a ticket booking system in Go and PostgreSQL that gets this right, with a web page that replays what happened step by step.

[![Replay of two buyers going for seat C-07, first without protection and then with it](docs/images/film-race.png)](docs/DEMO.md)

[![check](https://github.com/ja-m03/rush/actions/workflows/check.yml/badge.svg)](https://github.com/ja-m03/rush/actions/workflows/check.yml)

It covers seat holds that expire, payments that time out or arrive late, a waiting room for large sales, and a live seat map. The buyers are simulated and the payment provider is a fake one that is part of the project, so no real money is involved.

In the largest test, on 25 December 2026, 10,000 simulated buyers went after 1,000 seats within 30 seconds, all on one Windows PC. Every seat was sold exactly once ([results](evidence/benchmarks/runs/20261226T020803-crowd-release-after)).

Built with Go, PostgreSQL, Redis, TypeScript and Next.js. Tested with Playwright and k6, monitored with Prometheus and Grafana.

## Getting started

You need Windows x64 and Node 22 or newer.

```powershell
node scripts/rush.mjs bootstrap
```

```powershell
node scripts/rush.mjs demo
```

Open http://127.0.0.1:8090 and click **Watch the race**.

`bootstrap` downloads Go, PostgreSQL, GCC and Redis into the `.tools` folder. Nothing is installed on your system. If you prefer Docker, use `node scripts/rush.mjs demo --docker`.

Other useful commands, all run as `node scripts/rush.mjs <command>`:

| Command | What it does |
| --- | --- |
| `down` | Stops everything and keeps the data |
| `replay` | Serves only the recorded page, without a database |
| `doctor` | Checks that your setup is ready |
| `duel` | Runs the two-buyer race in the terminal |
| `verify <run>` | Checks a finished sale for double bookings and wrong payments |
| `faults` | Runs all 24 failure scenarios |
| `test` | Fast tests |
| `integration` | Tests against a real PostgreSQL |
| `help` | Lists the rest |

## The problem

The obvious way to book a seat is to check whether it is free and then save the booking. That breaks when two requests run at the same time. These are the timings from a recorded run of that version:

| Time | |
| --- | --- |
| 2.2 ms | Both ask whether C-07 is free, and both get a yes |
| 2.2 ms | Both write a booking |
| 11.2 ms | Mara is told: confirmed |
| 11.8 ms | Jonah is told: confirmed |

The second write overwrites the first, so afterwards the seat table shows one seat with one owner and looks correct. The double sale only shows up in the orders. For that reason the checker in this project compares orders and payments, not just seats. The [incident report](docs/INCIDENT.md) goes through this run in detail.

## How it works

To hold a seat, the API locks the seat's row, checks the time, and writes the hold in one transaction. Buyers who want the same seat wait for that lock one after another. A unique index in the database also rejects a second active booking for a seat, in case the application code has a bug.

Payment runs in the background. Calling a slow payment provider while holding a lock would block everyone waiting for that seat, so the API only stores a payment job, in the same transaction as the booking change. A worker picks the job up and calls the provider. If the worker crashes, another one takes over and retries with the same idempotency key, so the buyer is not charged twice. The downside is that the buyer first sees "payment started" and gets the confirmation a little later.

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

[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) describes each part and what happens when it fails. The reasons behind the design are in [docs/decisions](docs/decisions).

## Testing

- 100 buyers for a single seat, repeated ten times. There was one winner every time ([results](evidence/gates/p02.json)).
- 24 failure scenarios, such as a worker killed right after taking a payment, a lost reply, or a payment approved after the seat went to someone else ([results](evidence/scenarios/matrix.json)).
- A separate read-only checker that shares no code with the booking logic. It was itself tested against [23 kinds of damaged data](evidence/verification/corruption.json).
- Mutation tests, where the code is broken on purpose to see whether a test notices. 108 of 108 broken versions were caught.

The full list, with links to the raw results, is in [docs/EVIDENCE.md](docs/EVIDENCE.md).

## Load test

In the 10,000-buyer test about 3,000 buyers were active at the busiest moment, sharing 64 connections. Joining the waiting room was the slowest step. Changing how that works made joining about 40% faster when measured alone, but it did not make a full sale faster. [docs/BENCHMARKS.md](docs/BENCHMARKS.md) has all the runs and an explanation.

## Screenshots

A recorded sale with 1,500 buyers and 1,000 seats, played at four times the speed:

![Seat map filling up during a recorded sale, with the history of seat C-07 next to it](docs/images/film-venue.png)

| Killing the payment worker during a sale | Looking up a slow payment |
| --- | --- |
| ![Steps of the failure scenario in which the payment worker is killed](docs/images/drills-1440.png) | ![Chart of all payments in a sale, with one of them opened](docs/images/operations-1440.png) |
| **Guided tour** | **Grafana dashboard** |
| ![Last step of the guided tour](docs/images/tour-4-1440.png) | ![Grafana dashboard during a live sale](docs/images/grafana.png) |

There are more in the [gallery](docs/GALLERY.md), including the mobile layout.

## Finding your way around the code

- Booking a seat: [`claim`](internal/booking/commands.go#L397) and [`lockSeats`](internal/booking/commands.go#L282)
- The unique index: [`one_active_reservation_per_seat`](db/migrations/0005_checkout.sql#L37)
- Payment jobs: [`Lease`](internal/booking/jobs.go#L86) and [`ask`](internal/worker/worker.go#L172)
- The checker: [`Complete`](internal/verify/complete.go#L232)
- Live updates and replay in the browser: [`apply`](web/src/lib/stream.ts#L88)

The [code tour](docs/CODE_TOUR.md) covers these in order. Problems that came up during development are written down in the [journal](docs/ENGINEERING_JOURNAL.md).

## Limitations

- Everything ran on one computer with one database. There is no replication, so losing that disk means losing the data.
- Payments are simulated, and there have been no real customers.
- The page has not been tried on a real phone, in Safari on a Mac, or with a screen reader.

More in [docs/LIMITS.md](docs/LIMITS.md).

## More documentation

[Demo script](docs/DEMO.md) · [Study notes](docs/STUDY.md) · [Release notes](docs/RELEASE.md) · [Build status](docs/BUILD_STATE.md) · [AI usage](AI_USAGE.md)
