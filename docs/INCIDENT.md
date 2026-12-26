# Incident report

Two things went wrong with seats in this project. The first was built to go wrong. The second was not.

| | Caused on purpose | Found by accident |
| --- | --- | --- |
| What | C-07 is sold twice | Spectators fall behind a long sale, and the sale itself becomes slower |
| Where | [experiments/baseline](../experiments/baseline/baseline.go), a separate program with a separate database | Every program that talks to the booking database |
| Status | Kept, because it is the exhibit | Fixed in P10 |
| Seen again | `node scripts/rush.mjs duel` | `node scripts/rush.mjs mutate "plans made for empty tables"` |

## 1. The seat that was sold twice

**What a visitor sees.** Two confirmations, two order numbers, one seat. The table of seats says "1 of 1 occupied".

**Timeline** of the [recorded run](../evidence/recordings/duel-baseline), in milliseconds from the start:

| ms | Mara | Jonah |
| --- | --- | --- |
| 0.0 |  | asks for C-07 |
| 0.0 | asks for C-07 |  |
| 5.9 | is told: free |  |
| 5.9 |  | is told: free |
| 6.0 | books it, without looking again |  |
| 6.0 |  | books it, without looking again |
| 21.2 |  | is told: confirmed, `ord_s89smczxdiu4s56u` |
| 21.9 | is told: confirmed, `ord_fwey4kejd8drgn6b` |  |
| 55.5 | The seat has one row, one owner, and is counted once | |

A barrier holds both until both have looked, so that it happens each time somebody watches. It does not create the fault: without the barrier it happened in 300 of 300 races on this computer ([counts](../evidence/baseline-unforced.json)).

**Which promise breaks.** I2: one owner for each seat. And the check that people usually write, counting occupied seats, still passes, because the second write replaces the first owner in the same row.

**Cause.** What was read is no longer true when it is used. No transaction and no condition connects the two.

**What the protected version does.** It locks the row of the seat, reads the clock only then, and writes only if the seat is still free: [`claim`](../internal/booking/commands.go#L397). Below that, [`one_active_reservation_per_seat`](../db/migrations/0005_checkout.sql#L37) refuses a second owner whatever the program does.

**Test.** [`TestRivalsQueueInsideTheDatabase`](../internal/httpapi/claims_test.go#L225) wants to see 16 rivals blocked on one row at the same time, so a program with one connection or a lock of its own does not pass by accident. Without the row lock it fails.

**What remains.** Buyers of one seat wait for each other. If the only copy of the database is lost, so are the sales.

## 2. The log that fell behind

**What happened.** On 24 December 2026, during P10, a test for slow spectators was changed to book ten seats at a time, only to make the test faster. It failed. After 25 seconds of selling, 47,770 of 50,280 changes were still waiting to be shown.

**Expected.** A change is visible to spectators some milliseconds after it was decided, however long the sale has been going on.

**Which promise breaks.** Not that a seat has one owner. All sales were right, and nothing was lost. What broke is that spectators see what is happening: the page would have shown a venue from many seconds ago and called it live. A sale that becomes slower the longer it lasts is also a sale that somebody notices first in the middle of it.

**How it was found out.** A small probe showed 800 changes at a time, again and again in one growing sale, and wrote down how long each query took. The same work needed more time in every round, up to a second. So the cost depended on how long the sale had lasted, not on how much there was to do. With plans made anew each time, every round took about 37 ms.

**Cause.** PostgreSQL makes a plan for a query and, on a connection that repeats it, keeps that plan. A sale starts with empty tables, and for an empty table reading everything is the best plan. A minute later the table has tens of thousands of rows, and the old plan still reads all of them, for each new row, also in the checks of foreign keys.

**Measured side by side**, nine seconds of heavy booking, single runs on one computer:

| | oldest change not shown yet | bookings and cancellations per 1.5 seconds, first and last |
| --- | --- | --- |
| plans are kept | 7.8 s | 3,242, then 2,004 |
| new plans for the projector only | 0.01 s | 3,326, then 1,566 |
| new plans everywhere | 0.01 s | 2,782, then 3,052 |

The first repair was the second line, and the test that had failed was content with it. The comparison then showed that booking itself lost a third to a half of its speed during a long sale. No earlier test was long enough to notice.

**Change.** One setting for every connection: [`force_custom_plan`](../internal/store/store.go#L32).

**Test.** [`TestLongSaleCostsNoMoreThanAShortOne`](../internal/httpapi/stream_test.go#L554) does not measure time. One connection works through a whole sale from the empty table on. Then the test counts how many rows PostgreSQL reads to show 100 more changes. It is about 200 with the setting and more than 130,000 without it:

```powershell
node scripts/rush.mjs mutate "plans made for empty tables"
```

**The test was wrong first.** The first version of the test opened a new connection at the end of the sale, and a new connection makes new plans anyway. It passed with the setting and without it. That came out only when P19 took the setting away on purpose and nothing failed. A test that has never been seen to fail is only a hope. This one is now tried without the setting each time gate P10 runs.

**What remains.** Planning is not free. With 10,000 buyers it takes about a third of the time the database spends on statements ([benchmark](BENCHMARKS.md)). Better would be fresh statistics during the sale and plans that are kept then. That is an experiment of its own and has not been done.

**What was learned.** Every earlier test had a short sale, and in a short sale nothing is wrong. It took one that lasts, and that one was there only because a test had been changed for another reason.

## Others, in short

- A spectator who was being sent a message in the moment the service stopped was cut off without a word. A test failed once in many rounds and was not simply run again ([journal, P18](ENGINEERING_JOURNAL.md#phase-18-packing-it)).
- The refusal of a request that is too large never reached a caller who was still sending. 20 of 20 were lost, and none after the repair ([`TestRefusalOfALargeBodyReachesACallerWhoIsStillSending`](../internal/httpkit/httpkit_test.go#L18)).
- Each killed worker left a terminal window behind, 328 of them, until the computer had no memory left ([journal, phase 13](ENGINEERING_JOURNAL.md#phase-13)).
