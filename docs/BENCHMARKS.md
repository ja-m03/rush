# How much this computer can serve

The largest crowd ever sent is also the largest that was verified clean: **10,000 scheduled buyers for 1,000 seats within 30 seconds**. All of them arrived, every seat was sold once, no request stayed without an answer, and a separate program found every buyer's story in the database. That is the limit of the input, not of the computer. More was not tried.

About 3,000 buyers were under way at the busiest moment, and never more than 64 requests, because the generator opens 64 connections. This is no claim about 10,000 people at once.

All numbers between the two marks below are written by `rush bench report` from the folders in [evidence/benchmarks/runs](../evidence/benchmarks/runs). Each folder is one measured run: its input with digest, versions, computer, source, times, traffic asked for and sent, answer times, waits, processor use, the separate check, and the command to repeat it. A folder is written once. The report stops if a file in it was changed later.

## How it was measured

- **Everything on one computer.** The load generator, the API, the payment worker, the synthetic payment provider, PostgreSQL and Redis share its processors. They talk over loopback, so there is no network in these numbers.
- **A new stack for each run**, with its own database, then a small crowd of 200 to warm it up. The warm-up is not counted. A run starts when the computer is less than 20% busy.
- **Two generators that never run together.** `sim` plays whole journeys: 10,000 buyers with a plan, a time to arrive, limited patience and their own payment behavior. k6 sends one kind of request at a fixed rate, whether or not the answers keep up. It answers "how much of this", never "how many buyers".
- **Three times are kept apart.** The time of a request from sending to the full reply. The time outside of it: in the line, until a payment is worked on, until a change is visible, or waiting for one of the generator's own connections. And the time from a buyer's planned arrival to the end of their story.
- **Refusals are not mixed with successes.** Each answer has its own row, because "that seat is taken" is a correct answer and usually a faster one.
- **Clean** means: every planned buyer was sent, none was dropped, cut off or failed, every request got an answer, and the separate checker found all eight invariants holding.
- PostgreSQL runs with its normal safety: every commit is on the disk before it is answered. `pg_stat_statements` counts statements in all runs, which costs a little in all of them.

<!-- measured: written by `rush bench report`, do not edit -->

Computer: AMD Ryzen 7 3700X 8-Core Processor, 16 logical CPUs, 32 GiB of memory, win32 10.0.26100. Versions: Go 1.27.5, PostgreSQL 18.1, Redis 8.12.2, k6 v2.4.0. Source: `worktree-304447bd5157`.

### Largest workload
|  | buyers | run | what happened |
| --- | --- | --- | --- |
| attempted | 10,000 | `20261226T020803-crowd-release-after` | 10,000 of 10,000 arrived, 0 dropped, 1,000 of 1,000 seats booked, 87,505 requests, checker: ONE_WINNER |
| verified clean | 10,000 | `20261226T020803-crowd-release-after` | 10,000 of 10,000 arrived, 0 dropped, 1,000 of 1,000 seats booked, 87,505 requests, checker: ONE_WINNER |

These are scheduled buyers, each with a time to arrive. They are not all there at once: the table below has the most that were under way at one moment.

### More buyers, everything else the same
| median (lowest to highest) | 2,500 buyers, 3 runs | 5,000 buyers, 3 runs | 10,000 buyers, 3 runs |
| --- | --- | --- | --- |
| clean | 3 of 3 | 3 of 3 | 3 of 3 |
| dropped, never started or interrupted | 0 | 0 | 0 |
| requests without an answer | 0 | 0 | 0 |
| requests a second, whole run | 733 (728 to 1,382) | 2,123 (2,031 to 2,131) | 2,621 (2,471 to 2,769) |
| most requests in flight | 64 | 64 | 64 |
| connections opened | 64 | 64 | 64 |
| most buyers under way | 197 (186 to 711) | 1,515 (1,438 to 1,633) | 3,022 (2,956 to 3,252) |
| different buyers who got a turn | 2,300 | 4,600 (4,547 to 4,600) | 4,347 (4,131 to 4,660) |
| every seat sold after | none | 30.3 s | 19.5 s (18 s to 21.5 s) |
| join, p50 | 2.4 ms (2.2 ms to 17 ms) | 9.7 ms (8.7 ms to 12 ms) | 48 ms (46 ms to 50 ms) |
| join, p95 | 10 ms (7.6 ms to 138 ms) | 100 ms (96 ms to 137 ms) | 121 ms (116 ms to 131 ms) |
| join, p99 | 47 ms (19 ms to 260 ms) | 115 ms (114 ms to 230 ms) | 213 ms (202 ms to 218 ms) |
| told to try joining again | 0 | 0 | 1,591 (1,224 to 5,839) |
| hold a seat, p50 | 6 ms (5.7 ms to 24 ms) | 15 ms | 7.9 ms (7.4 ms to 8.6 ms) |
| hold a seat, p95 | 17 ms (14 ms to 62 ms) | 28 ms (27 ms to 37 ms) | 19 ms (16 ms to 21 ms) |
| hold refused, seat taken, p95 | 4.9 ms (4.8 ms to 34 ms) | 15 ms (15 ms to 16 ms) | 7.3 ms (6.8 ms to 9.7 ms) |
| start to pay, p95 | 21 ms (13 ms to 52 ms) | 28 ms (28 ms to 41 ms) | 17 ms (16 ms to 21 ms) |
| wait for a turn, p95 | 48 ms (48 ms to 2.4 s) | 5.6 s (5.1 s to 6.7 s) | 8.8 s (8.6 s to 9.8 s) |
| wait until a payment is worked on, p95 | 97 ms (69 ms to 2 s) | 1.7 s (1.6 s to 2 s) | 508 ms (450 ms to 536 ms) |
| a change until spectators can see it, p95 | 31 ms (30 ms to 70 ms) | 46 ms (40 ms to 46 ms) | 35 ms (34 ms to 37 ms) |
| database connections of the API in use, at most | 15 (9 to 16) | 16 | 16 |
| waits for one of them | 808 (484 to 41,053) | 46,084 (45,819 to 49,913) | 12,164 (11,642 to 15,983) |
| time spent in those waits | 5.1 s (4.5 s to 225.8 s) | 112.9 s (94.2 s to 123.1 s) | 7.9 s (6.7 s to 9.8 s) |
| wait for one of the generator's own connections, p95 of joins | 0 ms (0 ms to 92 ms) | 87 ms (80 ms to 108 ms) | 198 ms (176 ms to 294 ms) |
| generator behind its schedule, at most | 32 ms (4.6 ms to 40 ms) | 19 ms (18 ms to 25 ms) | 12 ms (6 ms to 14 ms) |
| generator, CPUs at most | 0.5 (0.5 to 0.8) | 0.8 | 1 (0.9 to 1.3) |
| PostgreSQL, CPUs at most | 7.2 (6.5 to 10.4) | 11.2 (10.5 to 11.4) | 8.5 (8.3 to 8.7) |
| API, CPUs at most | 1.7 (1.4 to 1.9) | 2.7 (2.4 to 2.8) | 3.1 (2.9 to 3.3) |
| whole computer busy, at most | 96% (81% to 100%) | 100% | 100% (99% to 100%) |
| checking afterwards | 8.7 s (8.4 s to 8.9 s) | 8.7 s (8.6 s to 9.2 s) | 17.2 s (16.6 s to 24.3 s) |

### From planned arrival to the end of each buyer's story, 10,000 buyers
| ending | buyers | p50 | p95 | p99 |
| --- | --- | --- | --- | --- |
| sold out | 4,503 (4,424 to 4,897) | 2.1 s (2 s to 4.4 s) | 9.3 s (9.3 s to 12.7 s) | 12.3 s (11.7 s to 15.7 s) |
| seats gone | 3,187 (2,981 to 3,435) | 8.8 s (8.4 s to 10 s) | 10.7 s (10.2 s to 12.9 s) | 11.9 s (11 s to 14.8 s) |
| booked | 1,000 | 3.7 s (3.6 s to 4.6 s) | 7.2 s (6.9 s to 8.1 s) | 9.1 s (8.9 s to 10.6 s) |
| browsed | 800 | 29 ms (22 ms to 111 ms) | 374 ms (326 ms to 522 ms) | 473 ms (364 ms to 574 ms) |
| gave up | 270 (250 to 424) | 6.8 s (6.8 s to 7.7 s) | 9.6 s (9.4 s to 11.2 s) | 10.8 s (10.8 s to 13.4 s) |
| declined | 50 (49 to 50) | 3.6 s (3.6 s to 4.6 s) | 7.6 s (7.3 s to 8.8 s) | 9.2 s (9.1 s to 10.6 s) |
| hold ran out | 21 (21 to 23) | 7.9 s (7.9 s to 8.5 s) | 12.6 s (11.7 s to 13.8 s) | 14 s (12.5 s to 15.4 s) |
| turned away | 1 (1 to 13) | 5.3 s (4.2 s to 5.5 s) | 5.3 s (4.2 s to 8.6 s) | 5.3 s (4.2 s to 8.6 s) |

Planning took 35% (34% to 36%) of the time PostgreSQL spent on statements with 10,000 buyers: 47 s (44 s to 50 s) for 471,662 (442,059 to 477,406) plans.

### Before and after the one change, comparison 1 of 2
| median (lowest to highest) | before, 3 runs each | after, 3 runs each | change |
| --- | --- | --- | --- |
| joining alone: joins a second | 957 (950 to 980) | 1,327 (1,319 to 1,370) | +39% |
| joining alone: p95 of an accepted join | 338 ms (336 ms to 345 ms) | 199 ms (192 ms to 242 ms) | −41% |
| joining alone: sent away at the door | 3,558 (3,435 to 3,610) | 1,432 (1,171 to 1,475) | −60% |
| 10,000 buyers: join, p50 | 58 ms (54 ms to 76 ms) | 73 ms (70 ms to 73 ms) | +26% |
| 10,000 buyers: join, p95 | 121 ms (117 ms to 122 ms) | 119 ms (117 ms to 120 ms) | −1% |
| 10,000 buyers: join, p99 | 201 ms (180 ms to 205 ms) | 204 ms (177 ms to 220 ms) | +1% |
| 10,000 buyers: told to try joining again | 1,013 (936 to 2,924) | 194 (0 to 449) | −81% |
| 10,000 buyers: hold a seat, p50 | 7.2 ms (7.1 ms to 7.7 ms) | 7.2 ms (7 ms to 7.3 ms) | +1% |
| 10,000 buyers: ask for one's place, p50 | 2.9 ms (1.8 ms to 2.9 ms) | 1.9 ms (1.7 ms to 2.2 ms) | −36% |
| 10,000 buyers: wait for a connection of the generator before a join, p95 | 185 ms (183 ms to 224 ms) | 132 ms (127 ms to 153 ms) | −29% |
| 10,000 buyers: from planned arrival to a booked seat, p50 | 3.5 s (3.5 s to 4 s) | 3.2 s (3 s to 3.5 s) | −9% |
| 10,000 buyers: every seat sold after | 19.3 s (17 s to 19.8 s) | 16.8 s (16.5 s to 17 s) | −13% |
| 10,000 buyers: statements that count the line | 7,231 (6,621 to 7,289) | 0 | −100% |
| 10,000 buyers: time those statements took | 6.5 s (5.6 s to 6.5 s) | 0 ms | −100% |

| predicted before measuring | measured |  |
| --- | --- | --- |
| Joining alone, more requests than can be served: at least 25% more joins are served per second | +39% | right |
| 10,000 buyers: the middle time to join falls by at least 20%, because each of the four places at the door is free sooner | +26% | **wrong** |
| 10,000 buyers: the middle time to hold a seat stays within 15%, because buying does not count anybody | +1% | right |

Every run after the change was better than every run before it in: joining alone: joins a second; joining alone: p95 of an accepted join; joining alone: sent away at the door; 10,000 buyers: told to try joining again; 10,000 buyers: wait for a connection of the generator before a join, p95; 10,000 buyers: from planned arrival to a booked seat, p50; 10,000 buyers: statements that count the line; 10,000 buyers: time those statements took. Elsewhere the runs overlap, and a difference between the medians may be chance.

### Before and after the one change, comparison 2 of 2
| median (lowest to highest) | before, 3 runs each | after, 3 runs each | change |
| --- | --- | --- | --- |
| joining alone: joins a second | 933 (927 to 1,002) | 1,357 (1,056 to 1,434) | +45% |
| joining alone: p95 of an accepted join | 344 ms (339 ms to 353 ms) | 206 ms (197 ms to 275 ms) | −40% |
| joining alone: sent away at the door | 3,705 (3,335 to 3,753) | 1,197 (734 to 3,072) | −68% |
| 10,000 buyers: join, p50 | 62 ms (56 ms to 68 ms) | 60 ms (47 ms to 69 ms) | −2% |
| 10,000 buyers: join, p95 | 133 ms (125 ms to 137 ms) | 125 ms (114 ms to 128 ms) | −6% |
| 10,000 buyers: join, p99 | 198 ms (195 ms to 204 ms) | 209 ms (175 ms to 211 ms) | +6% |
| 10,000 buyers: told to try joining again | 4,694 (3,125 to 5,262) | 2,554 (15 to 5,447) | −46% |
| 10,000 buyers: hold a seat, p50 | 7.9 ms (7.6 ms to 8.3 ms) | 8 ms (7 ms to 8.3 ms) | +2% |
| 10,000 buyers: ask for one's place, p50 | 9.5 ms (3.5 ms to 11 ms) | 4 ms (2.1 ms to 9 ms) | −57% |
| 10,000 buyers: wait for a connection of the generator before a join, p95 | 252 ms (243 ms to 286 ms) | 215 ms (128 ms to 293 ms) | −15% |
| 10,000 buyers: from planned arrival to a booked seat, p50 | 4.4 s (4 s to 4.7 s) | 4 s (3.2 s to 4.5 s) | −11% |
| 10,000 buyers: every seat sold after | 20.3 s (17.8 s to 20.3 s) | 17.8 s (16.8 s to 23 s) | −12% |
| 10,000 buyers: statements that count the line | 7,114 (6,678 to 7,140) | 0 | −100% |
| 10,000 buyers: time those statements took | 6.3 s (5.9 s to 6.7 s) | 0 ms | −100% |

| predicted before measuring | measured |  |
| --- | --- | --- |
| Joining alone, more requests than can be served: at least 25% more joins are served per second | +45% | right |
| 10,000 buyers: the middle time to join falls by at least 20%, because each of the four places at the door is free sooner | −2% | **wrong** |
| 10,000 buyers: the middle time to hold a seat stays within 15%, because buying does not count anybody | +2% | right |

Every run after the change was better than every run before it in: joining alone: joins a second; joining alone: p95 of an accepted join; joining alone: sent away at the door; 10,000 buyers: statements that count the line; 10,000 buyers: time those statements took. Elsewhere the runs overlap, and a difference between the medians may be chance.

### One kind of request alone, sent by k6
- **ask**: GET admissions/me, by buyers in a line of 2,000.
- **claim**: POST a hold on a seat nobody else wants, then cancel it. One step is two requests.
- **look**: GET a seat, public.
- **rivals**: POST a hold, everybody on the same seat.

| profile | steps asked for a second | answered a second | p50 | p95 | p99 | sent away at the door | not sent by k6 | no or unexpected answer |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| ask | 1,000 | 1,000 | 0.5 ms | 1.1 ms | 1.6 ms (1.6 ms to 1.8 ms) | 0 | 0 | 0 |
| ask | 2,000 | 2,000 | 1 ms (1 ms to 1.1 ms) | 1.2 ms (1.1 ms to 2.2 ms) | 5.9 ms (4.1 ms to 10 ms) | 0 | 0 | 0 |
| ask | 4,000 | 4,000 (3,982 to 4,000) | 1.1 ms (1.1 ms to 11 ms) | 9.1 ms (6.3 ms to 49 ms) | 13 ms (11 ms to 75 ms) | 0 (0 to 89) | 0 | 0 |
| ask | 6,000 | 4,514 (4,323 to 4,597) | 56 ms (54 ms to 57 ms) | 72 ms (70 ms to 74 ms) | 82 ms (72 ms to 93 ms) | 7,432 (7,015 to 8,385) | 0 | 0 |
| claim | 200 | 200 | 4.1 ms (3.9 ms to 4.1 ms) | 9.1 ms (7.7 ms to 13 ms) | 45 ms (43 ms to 55 ms) | 0 | 0 | 0 |
| claim | 400 | 400 | 4.2 ms (4.2 ms to 4.7 ms) | 5.4 ms (5.1 ms to 8.7 ms) | 22 ms (5.6 ms to 43 ms) | 0 | 0 | 0 |
| claim | 600 | 600 | 4.7 ms (4.3 ms to 4.7 ms) | 7.9 ms (6 ms to 23 ms) | 48 ms (27 ms to 75 ms) | 0 | 0 | 0 |
| claim | 800 | 800 | 4.4 ms (4.2 ms to 4.8 ms) | 45 ms (35 ms to 121 ms) | 80 ms (75 ms to 264 ms) | 0 | 0 | 0 |
| look | 2,000 | 2,000 | 0.5 ms | 1.1 ms (0.7 ms to 1.1 ms) | 3 ms (2 ms to 3.3 ms) | 0 | 0 | 0 |
| look | 4,000 | 4,000 | 0.5 ms | 1 ms (0.7 ms to 1.1 ms) | 2.7 ms (2.2 ms to 3.6 ms) | 0 | 0 | 0 |
| look | 8,000 | 8,000 (8,000 to 8,001) | 0.5 ms (0.5 ms to 0.6 ms) | 1.9 ms (1.1 ms to 9.2 ms) | 4.4 ms (3.9 ms to 30 ms) | 0 | 0 (0 to 6) | 0 |
| look | 12,000 | 11,915 (11,669 to 12,000) | 0.7 ms (0.6 ms to 2.2 ms) | 13 ms (4.1 ms to 30 ms) | 26 ms (8.7 ms to 43 ms) | 0 | 421 (0 to 1,659) | 0 |
| rivals | 250 | 250 | 2.1 ms (2.1 ms to 2.2 ms) | 2.9 ms (2.7 ms to 3.2 ms) | 5.6 ms (4.4 ms to 8.4 ms) | 0 | 0 | 0 |
| rivals | 500 | 500 | 2.1 ms (2.1 ms to 2.2 ms) | 3.1 ms (2.7 ms to 3.1 ms) | 5.3 ms (3.7 ms to 16 ms) | 0 | 0 | 0 |
| rivals | 750 | 750 | 2.1 ms (2.1 ms to 2.5 ms) | 26 ms (19 ms to 33 ms) | 71 ms (65 ms to 76 ms) | 0 | 0 | 0 |
| rivals | 1,000 | 1,000 | 36 ms (33 ms to 50 ms) | 58 ms (45 ms to 73 ms) | 60 ms (48 ms to 99 ms) | 0 | 0 | 0 |

k6 had at most 400 workers. "Not sent" means that all of them were waiting for an answer. For rivals, the answer counted is the refusal: one buyer gets the seat.

### Every run
Also those that failed or were not clean. Tables above use the newest set of each kind.

| run | set | order | clean | result |
| --- | --- | --- | --- | --- |
| `20261226T012840-endpoint-join-before` | 2026-12-26T01:28:39Z compare | 1 | yes | 1600/s: 9601 sent, 0 not sent |
| `20261226T012908-crowd-release-before` | 2026-12-26T01:28:39Z compare | 2 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T013018-endpoint-join-after` | 2026-12-26T01:28:39Z compare | 3 | yes | 1600/s: 9600 sent, 0 not sent |
| `20261226T013045-crowd-release-after` | 2026-12-26T01:28:39Z compare | 4 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T013158-endpoint-join-after` | 2026-12-26T01:28:39Z compare | 5 | yes | 1600/s: 9600 sent, 0 not sent |
| `20261226T013225-crowd-release-after` | 2026-12-26T01:28:39Z compare | 6 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T013334-endpoint-join-before` | 2026-12-26T01:28:39Z compare | 7 | yes | 1600/s: 9601 sent, 0 not sent |
| `20261226T013402-crowd-release-before` | 2026-12-26T01:28:39Z compare | 8 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T013517-endpoint-join-before` | 2026-12-26T01:28:39Z compare | 9 | yes | 1600/s: 9601 sent, 0 not sent |
| `20261226T013547-crowd-release-before` | 2026-12-26T01:28:39Z compare | 10 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T013700-endpoint-join-after` | 2026-12-26T01:28:39Z compare | 11 | yes | 1600/s: 9601 sent, 0 not sent |
| `20261226T013727-crowd-release-after` | 2026-12-26T01:28:39Z compare | 12 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T013843-crowd-rung-2500-now` | 2026-12-26T01:38:43Z ladder | 1 | yes | 2,500 arrived, 989 booked, ONE_WINNER |
| `20261226T013948-crowd-rung-5000-now` | 2026-12-26T01:38:43Z ladder | 2 | yes | 5,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T014050-crowd-release-now` | 2026-12-26T01:38:43Z ladder | 3 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T014207-crowd-release-now` | 2026-12-26T01:38:43Z ladder | 4 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T014318-crowd-rung-5000-now` | 2026-12-26T01:38:43Z ladder | 5 | yes | 5,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T014420-crowd-rung-2500-now` | 2026-12-26T01:38:43Z ladder | 6 | yes | 2,500 arrived, 988 booked, ONE_WINNER |
| `20261226T014523-crowd-rung-2500-now` | 2026-12-26T01:38:43Z ladder | 7 | yes | 2,500 arrived, 988 booked, ONE_WINNER |
| `20261226T014626-crowd-rung-5000-now` | 2026-12-26T01:38:43Z ladder | 8 | yes | 5,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T014728-crowd-release-now` | 2026-12-26T01:38:43Z ladder | 9 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T014840-endpoint-look-now` | 2026-12-26T01:48:40Z endpoints | 1 | yes | 2000/s: 9999 sent, 0 not sent; 4000/s: 19998 sent, 0 not sent; 8000/s: 40003 sent, 0 not sent; 12000/s: 60002 sent, 0 not sent |
| `20261226T014930-endpoint-ask-now` | 2026-12-26T01:48:40Z endpoints | 2 | yes | 1000/s: 5001 sent, 0 not sent; 2000/s: 10000 sent, 0 not sent; 4000/s: 20001 sent, 0 not sent; 6000/s: 30000 sent, 0 not sent |
| `20261226T015019-endpoint-claim-now` | 2026-12-26T01:48:40Z endpoints | 3 | yes | 200/s: 1001 sent, 0 not sent; 400/s: 2000 sent, 0 not sent; 600/s: 3000 sent, 0 not sent; 800/s: 4000 sent, 0 not sent |
| `20261226T015108-endpoint-rivals-now` | 2026-12-26T01:48:40Z endpoints | 4 | yes | 250/s: 1251 sent, 0 not sent; 500/s: 2501 sent, 0 not sent; 750/s: 3751 sent, 0 not sent; 1000/s: 5001 sent, 0 not sent |
| `20261226T015157-endpoint-rivals-now` | 2026-12-26T01:48:40Z endpoints | 5 | yes | 250/s: 1251 sent, 0 not sent; 500/s: 2501 sent, 0 not sent; 750/s: 3750 sent, 0 not sent; 1000/s: 5001 sent, 0 not sent |
| `20261226T015247-endpoint-claim-now` | 2026-12-26T01:48:40Z endpoints | 6 | yes | 200/s: 1001 sent, 0 not sent; 400/s: 2000 sent, 0 not sent; 600/s: 3001 sent, 0 not sent; 800/s: 4001 sent, 0 not sent |
| `20261226T015336-endpoint-ask-now` | 2026-12-26T01:48:40Z endpoints | 7 | yes | 1000/s: 5001 sent, 0 not sent; 2000/s: 10001 sent, 0 not sent; 4000/s: 20001 sent, 0 not sent; 6000/s: 30002 sent, 0 not sent |
| `20261226T015429-endpoint-look-now` | 2026-12-26T01:48:40Z endpoints | 8 | no | 2000/s: 10001 sent, 0 not sent; 4000/s: 20001 sent, 0 not sent; 8000/s: 40000 sent, 6 not sent; 12000/s: 58343 sent, 1659 not sent |
| `20261226T015519-endpoint-look-now` | 2026-12-26T01:48:40Z endpoints | 9 | no | 2000/s: 10001 sent, 0 not sent; 4000/s: 19998 sent, 0 not sent; 8000/s: 39998 sent, 0 not sent; 12000/s: 59577 sent, 421 not sent |
| `20261226T015609-endpoint-ask-now` | 2026-12-26T01:48:40Z endpoints | 10 | yes | 1000/s: 5000 sent, 0 not sent; 2000/s: 10001 sent, 0 not sent; 4000/s: 20001 sent, 0 not sent; 6000/s: 30001 sent, 0 not sent |
| `20261226T015704-endpoint-claim-now` | 2026-12-26T01:48:40Z endpoints | 11 | yes | 200/s: 1000 sent, 0 not sent; 400/s: 2000 sent, 0 not sent; 600/s: 3000 sent, 0 not sent; 800/s: 4001 sent, 0 not sent |
| `20261226T015757-endpoint-rivals-now` | 2026-12-26T01:48:40Z endpoints | 12 | yes | 250/s: 1251 sent, 0 not sent; 500/s: 2501 sent, 0 not sent; 750/s: 3751 sent, 0 not sent; 1000/s: 5000 sent, 0 not sent |
| `20261226T015910-endpoint-join-before` | 2026-12-26T01:59:10Z compare | 1 | yes | 1600/s: 9601 sent, 0 not sent |
| `20261226T015939-crowd-release-before` | 2026-12-26T01:59:10Z compare | 2 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T020048-endpoint-join-after` | 2026-12-26T01:59:10Z compare | 3 | yes | 1600/s: 9601 sent, 0 not sent |
| `20261226T020118-crowd-release-after` | 2026-12-26T01:59:10Z compare | 4 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T020227-endpoint-join-after` | 2026-12-26T01:59:10Z compare | 5 | yes | 1600/s: 9601 sent, 0 not sent |
| `20261226T020254-crowd-release-after` | 2026-12-26T01:59:10Z compare | 6 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T020410-endpoint-join-before` | 2026-12-26T01:59:10Z compare | 7 | yes | 1600/s: 9600 sent, 0 not sent |
| `20261226T020440-crowd-release-before` | 2026-12-26T01:59:10Z compare | 8 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T020550-endpoint-join-before` | 2026-12-26T01:59:10Z compare | 9 | yes | 1600/s: 9601 sent, 0 not sent |
| `20261226T020618-crowd-release-before` | 2026-12-26T01:59:10Z compare | 10 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |
| `20261226T020732-endpoint-join-after` | 2026-12-26T01:59:10Z compare | 11 | yes | 1600/s: 9600 sent, 0 not sent |
| `20261226T020803-crowd-release-after` | 2026-12-26T01:59:10Z compare | 12 | yes | 10,000 arrived, 1,000 booked, ONE_WINNER |

<!-- end of measured -->

## The bottleneck, and the one change

Joining the line was by far the slowest thing a buyer does in a crowd of 10,000: 54 to 76 ms in the middle, where holding a seat takes 7 or 8. Everybody who joins has to change the same row, the one that gives out the numbers. Only four may try at once, so that joining never takes the connections that buyers need. And after each join, one more statement counted everybody in front: about 7,000 counts in a sale, 0.9 ms each.

The number was not worth counting. Whoever is newest has everybody else in front of them, and the row that was just changed knows how many that are. So the count is gone, and only it. What this should do was [written down first](../evidence/benchmarks/prediction.json).

- **Joining alone** serves about 40% more people a second. That was predicted.
- **In a whole crowd the time to join did not fall.** That was predicted too, and it is wrong, in both comparisons.

The wait only moved. While somebody was being counted for, they held one of the four places but not the row. Without the count those four are back at the row sooner and wait there instead: changing it took 2.8 to 3.1 ms on average before, and 3.8 to 4.6 after. The people outside noticed something else. In the first comparison far fewer were told to try again, and in both a seat was booked about 10% sooner in the middle, but there the runs of the second comparison overlap.

The next limit is therefore the row itself, which stays locked while three messages go back and forth and the commit reaches the disk. That would be the next experiment.

## A surprise worth keeping

**Half as many buyers were harder on the service than all of them.**

With 5,000 buyers, requests waited for a database connection about 46,000 times, 94 to 123 seconds in total. With 10,000 it was about 12,000 times and 8 seconds. Payments waited 1.7 seconds before anybody worked on them, instead of half a second. After four seconds 155 to 210 seats were sold, and with twice the crowd 329 to 435.

A buyer who has started to pay asks every 60 ms how it went, and each answer costs the database more than 2 ms. With 5,000 buyers the line hardly slows anybody down, so up to 250 people reach the payment together. Their questions take the processors that the payments need, the payments take longer, and so everybody asks more often: 16,000 to 19,000 questions instead of about 2,000. In the crowd of 10,000 the slow line lets people through more evenly. **The bottleneck I wanted to remove was also protecting the payments.**

The clearest sign is the crowd of 2,500. The same file, the same program, three runs: twice 450 seats were sold after four seconds, once 126, with 22,060 questions instead of about 2,000. Such a service has two states, and a small push decides which one it stays in. The slow run was the first of its set, and I do not know what the push was.

This is an explanation that fits all nine runs, not a proof: no run has changed how often buyers ask. The obvious experiment is to let them ask less often the longer it takes, or to tell them through the stream that spectators already use. No sale was wrong because of it. In all these runs every seat was sold to one buyer, only later.

Two smaller ones, from looking for the bottleneck:

- PostgreSQL has an index that finds a buyer's hold at once, and does not use it. A sale fills empty tables within seconds, no statistics exist yet, and it picks the index for seats and reads up to 1,000 rows.
- A third of the database's statement time is spent on planning, 47 seconds in one sale, for statements that never change. [Decision 17](decisions/0017-measure-then-change-one-thing.md) says why that is still so.

## Why it can be different on another computer

- **Processors.** The database works on many of them at once here, next to the generator. With fewer cores all of them wait for each other, and joining becomes slow at a smaller crowd. With the generator on a second computer the service would have more to itself.
- **The disk.** Each join, hold and payment waits until its commit is on the disk. An SSD that confirms in 0.2 ms and one that takes 2 ms give different answers at the row that everybody in the line has to pass, because that row is locked while the commit is written.
- **The network.** Over loopback a round trip costs almost nothing. The join makes several of them to the database while it holds the row. With half a millisecond for each, the number of joins a second falls whatever the processors do.
- **What else is running**, the temperature of the processor, and other versions of PostgreSQL or Go. That is why the runs take turns, and why each table shows the lowest and the highest value and not only the middle.
- **Who wins** is different every time, also on the same computer. The frozen input says what people intend, not what they get.

## What these numbers do not say

- They belong to the source named in each run. One thing in the service has changed since: [how it says goodbye to spectators when it stops](ENGINEERING_JOURNAL.md#phase-18-packing-it). No buyer's request passes through that code. 10,000 buyers were sent once more to the newer source, and all of them were accounted for ([gate P16](../evidence/gates/p16.json)). The tables were not measured again.
- 10,000 scheduled buyers are not 10,000 people at the same moment. The table says how many were under way at once.
- The generator opens at most 64 connections. With 10,000 buyers they are all in use during the rush, so requests also wait inside the generator. That wait is shown and is not part of the service's answer time. Real visitors would each have their own connection, and the service would see a higher peak.
- The k6 profile for joining lets the line grow far beyond the 2,500 places a real sale here allows. That makes counting the line more expensive than in a real sale, so its gain is the upper end. The crowd shows what is left of it in a whole sale.
- Three runs each show a direction and a spread. They are no proof of small differences. The same program needed 48 ms to join in the ladder and 73 ms in the first comparison, half an hour apart. Compare inside one table, not between two.
- One computer, one operating system, synthetic payments. Nothing here is a promise for a server.

## Run it again

k6 is fetched once, 30 MB, into `.tools`:

```powershell
node scripts/rush.mjs bootstrap --bench
```

Whether everything works, in less than a minute:

```powershell
node scripts/rush.mjs bench
```

The rest uses the whole computer for minutes and has to be asked for. It needs 8 logical CPUs, 6 GB of free memory and 5 GB of free disk, and the normal stack must be stopped:

```powershell
node scripts/rush.mjs bench compare --heavy
```

```powershell
node scripts/rush.mjs bench ladder --heavy
```

```powershell
node scripts/rush.mjs bench endpoints --heavy
```

```powershell
node scripts/rush.mjs bench report
```

Only the 10,000 buyers, once: `make bench PROFILE=release SEED=42 CONFIRM_HEAVY=1`, or without make:

```powershell
node scripts/rush.mjs bench release --heavy
```
