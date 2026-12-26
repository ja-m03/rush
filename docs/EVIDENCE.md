# What was found, with its file

One Windows 11 computer with a Ryzen 7 3700X, PostgreSQL 18.1, clients and database side by side, 24 to 26 December 2026. Each number below is compared with its file by `node scripts/rush.mjs release-check`, so the table cannot say one thing and the file another.

| Question | Result | Evidence |
| --- | --- | --- |
| Does check-then-write sell a seat twice when both buyers read first? | Yes. Two orders, and a seat count that looks fine | [recording](../evidence/recordings/duel-baseline) |
| Does it still happen without a barrier forcing the order? | 300 of 300 races on this machine | [counts](../evidence/baseline-unforced.json) |
| Does the protected claim pick one buyer out of 100? | 10 of 10 races: 1 paid order, 99 documented conflicts | [gate P02](../evidence/gates/p02.json) |
| Were the rivals really contending in the database? | 16 claims, the whole connection pool, blocked on one row at once | [gate P02](../evidence/gates/p02.json) |
| What if a request waits past a hold's deadline? | It is judged by when it got the seat, not when it was sent | [timeline](../evidence/expiry-race/timeline.txt) |
| What if the reply to a checkout never arrives? | 20 retries all got the original checkout: one order, one captured payment | [gate P06](../evidence/gates/p06.json) |
| What if a payment is approved after the seat went to somebody else? | It is voided, and the new owner keeps the seat | [timeline](../evidence/payments/late-approval.txt) |
| What if the payment is declined? | No order, and the next buyer gets the seat | [timeline](../evidence/payments/declined-then-sold.txt) |
| What if the payment service dies with requests open? | Some had taken effect, some had not. Resending each one left exactly one effect | [gate P05](../evidence/gates/p05.json) |
| What if the payment worker is killed mid-sale? | 16 payments interrupted at four moments by real kills. Each seat ended with one order and one captured payment | [stories](../evidence/recovery/stories.txt) |
| What if the booking service and its database crash after a sale? | Every row in 15 tables was the same after the restart | [gate P07](../evidence/gates/p07.json) |
| Can somebody jump the line, or be called twice? | No. In a line of 622 tickets, people were called strictly in order, also after Redis and the API had been killed | [gate P08](../evidence/gates/p08.json) |
| What if far more people come than the line can hold? | 3,000 people at a line for 600: two came early, then 619 got a ticket, 2,379 were asked to come back, and none got a server error. A purchase made in the middle of it took 223 ms | [gate P08](../evidence/gates/p08.json) |
| Is Redis worth running for the line? | Not for 100 people waiting (1.10 times the requests per second). For 10,000 it is: 3.0 times | [measurement](../evidence/position-cache/measurement.txt) |
| Can every buyer of a mixed crowd be accounted for? | Yes. 200 buyers for 80 seats: 77 got one, 123 did not, and each one's own account matches the database | [recording](../evidence/recordings/audience-smoke) |
| And of a full house? | Yes. 1,500 buyers for 1,000 seats: 882 got one, 618 did not. Each sold seat has one order number and one captured payment | [recording](../evidence/recordings/audience-show) |
| What does a run say that was stopped halfway? | `INCOMPLETE`: 71 buyers never arrived, 74 were cut off, and what was still open | [recording](../evidence/recordings/audience-stopped) |
| Do spectators see every change, even if they drop out? | Yes. 102 watched one sale, some left and came back, and the program that writes their log was killed. All ended with exactly the booked seats | [gate P10](../evidence/gates/p10.json) |
| How far behind are spectators? | On one machine: half of the 257 changes arrived within 41 ms of the decision. The slowest took 0.1 s, in a run in which the writer of the log was killed | [gate P10](../evidence/gates/p10.json) |
| Is the map of 1,000 seats smooth? | While that sale is played on a desktop, no frame was dropped. With the processor slowed four times, at the size of a phone, 39% were: about 30 pictures per second | [gate P11](../evidence/gates/p11.json) |
| What if somebody keeps clicking an experiment? | 20 clicks at once on each of the six: one started, 19 were refused, one sale each | [gate P12](../evidence/gates/p12.json) |
| What is left of an experiment that was stopped halfway? | Nothing: in all six no held seat, no open payment and no running worker, also right after the worker had been killed | [gate P12](../evidence/gates/p12.json) |
| In how many orders can two buyers collide in the browser model? | 6 without protection, of which 4 sell the seat twice. 14 with it, all with one order | [test](../web/tests/lab.test.ts) |
| Does playing a recording end with what the database had? | Yes. A sale was exported, played by the page's own code and compared with the tables: the same owner and version for all 80 seats | [gate P13](../evidence/gates/p13.json) |
| Does anybody notice if a recording was cut off or changed? | 26 of 26 changed copies were refused, also when the digests had been made to fit | [gate P13](../evidence/gates/p13.json) |
| Can one late payment be found among many? | Yes. From the chart to its trace to its seat, without knowing which one it was: 2.2 s, of which 2.0 s the provider was silent. The same number is in the logs of three programs | [gate P14](../evidence/gates/p14.json) |
| Do metrics grow with the number of buyers? | No. 1,554 series after a few buyers, after 200 more and after 1,500 more. 23,309 requests, and no label names a buyer, a sale or a seat | [gate P14](../evidence/gates/p14.json) |
| Does the service do what a separate model says, in orders nobody thought of? | Yes. 2,100 random sequences with 61,967 steps, compared after every step, no difference | [sequences](../evidence/verification/sequences.json) |
| Does the checker notice damaged evidence? | 23 of 23 kinds of damage, each for the right reason. The undamaged originals pass | [damage](../evidence/verification/corruption.json) |
| What happens in each of the 24 faults of the plan? | All 24 end as they should. The unprotected copy sells the seat twice, and three checkers say so | [matrix](../evidence/scenarios/matrix.json) |
| Can one stuck payment hide among many good sales? | No. It is named with its number of tries, and the check fails until it is settled | [reports](../evidence/verification/unresolved.json) |
| Does it survive in containers what it survives without? | The worker was killed in the middle of a crowd, and the next one finished its payment. API and database were restarted between sales, and the order was still there. Tried on one computer | [gate](../evidence/gates/containers.json) |
| Can everything be used at every size, in three browser engines and without a mouse? | Yes, at nine sizes from 320 to 1,920 pixels, also at 200% zoom. The tour tells the same story with every picture hidden | [review](DESIGN_REVIEW.md) |
| How much does a visitor load before the race can start? | 317 kB. On a simulated slow phone the first step of the race is on the screen after 2.5 s, on a laptop after 0.6 s | [measurement](../evidence/design/first-load.json) |
| Would a page with something wrong in it be let out? | 21 of 21 spoiled copies were refused: invented evidence, missing files, a password, a call to the local service | [gate P18](../evidence/gates/p18.json) |
| Would the tests notice if the protection were broken? | 107 of 107 sabotaged versions caught | gates [P02](../evidence/gates/p02.json), [P04](../evidence/gates/p04.json), [P05](../evidence/gates/p05.json), [P06](../evidence/gates/p06.json), [P07](../evidence/gates/p07.json), [P08](../evidence/gates/p08.json), [P09](../evidence/gates/p09.json), [P10](../evidence/gates/p10.json), [P11](../evidence/gates/p11.json), [P12](../evidence/gates/p12.json), [P13](../evidence/gates/p13.json), [P14](../evidence/gates/p14.json), [P15](../evidence/gates/p15.json) and [P16](../evidence/gates/p16.json) |

Except for the Redis comparison, these are results about correctness. How much one computer serves is in [BENCHMARKS.md](BENCHMARKS.md).

## Look for yourself

- **A recording**, without a browser and without a database:

  ```powershell
  node scripts/rush.mjs export check evidence/recordings/audience-show
  ```

- **A gate report** in `evidence/gates` has the steps, what each one found, the time and the source. A failed step would be in it as well.
- **The source** is named by a digest of the Go code, the migrations and the contracts, such as `worktree-` and twelve characters. Reports and recordings that name another source are refused by `release-check`. The benchmark runs may name an older one, and say so.
- **There is no success rate anywhere.** `node scripts/rush.mjs verify every` lists each sale that is not clean, with the reason.
