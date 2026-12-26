# Demo

Both are rehearsed by a program, which presses the same buttons and counts the words at 150 a minute. In the five minutes it adds 8 seconds for each change to another place, which is a guess. It writes down how long each step took ([rehearsal.json](../evidence/rehearsal.json)). It is not a person who talks. Practice it once aloud.

Before: `node scripts/rush.mjs demo`, and open http://127.0.0.1:8090.

## 60 seconds

| At | Do | Say |
| --- | --- | --- |
| 0 s | Point at C-07 | Two people want the same seat. |
| 3 s | **Watch the race**, then **Skip to outcome** | This version looks whether the seat is free and then books it. Both saw it free, so both were told yes. |
| 11 s | Point at the verdict | One seat, two orders. And the seat table says everything is fine. |
| 16 s | **Run with protection**, then **Skip to outcome** | Now live on this computer, with a lock in the database. One of them waits, finds the seat taken, and is told so. |
| 26 s | **Inspect the evidence**, then close it | A separate program that may only read found one order and one payment. |
| 31 s | **Break it**, choose **The payment worker is killed**, press **Run it live**, and when it is back **Skip to outcome** | Now I kill a program while it has a payment in its hands. That is a real process. The next one asks what happened to that payment instead of paying again. |
| 45 s | Point at **As promised** | Same payment, same order. You can check all of it without me. |

The winner changes between live runs. Say whichever name is on the screen.

## Five minutes

Open the files beforehand, and leave the page where the 60 seconds ended.

| At | Show | Say |
| --- | --- | --- |
| 0:00 | [The recorded sale of C-07](../evidence/recordings/duel-baseline/receipts.json) | You have seen the seat being sold twice. The interesting part is who notices. The table has one row for the seat with one owner, because the second write replaced the first. If you count seats, all is well. Only the receipts show two orders. So everything here is checked by comparing what people were told with what was stored. |
| 0:30 | [`lockSeats`](../internal/booking/commands.go#L282) and [`claim`](../internal/booking/commands.go#L397) | This is where it is decided. We wait for the row of the seat, and only then read the clock and look whether it is free. Whoever gets the row first is first. The write repeats the condition, so if somebody ever removes the lock, it stops instead of overwriting. |
| 1:00 | [`one_active_reservation_per_seat`](../db/migrations/0005_checkout.sql#L37) | And if all of that code were wrong, this index still allows only one living reservation for a seat. |
| 1:10 | `mutate "no lock on the seat row"` | I do not ask you to believe it. This takes the lock away on a copy and runs the tests. They fail, but look how: no seat is sold twice. The loser gets a server error instead of a clear answer. The index protects the seat, and the lock makes the answer a good one. |
| 1:45 | [The expiry race](../evidence/expiry-race/timeline.txt) | Time is the next trap. Both of these requests were sent before the deadline, and both got the row after it. What counts is when they got it. PostgreSQL has a function called now that would give the start of the transaction, and that would be wrong here. |
| 2:15 | [`ask`](../internal/worker/worker.go#L172) and [the stories](../evidence/recovery/stories.txt) | Payment must not happen while holding that row, because the provider may be slow. So the wish to pay is stored in the same transaction, and a worker carries it out. Here the worker was killed after the money was taken and before anybody wrote it down. The next one has the same operation number, sees that it is not the first try, and asks. It finds the payment. One payment, one order. The price is that the buyer hears started and not sold. |
| 2:55 | [The benchmark](BENCHMARKS.md) | How much can it take? I tried ten thousand scheduled buyers for a thousand seats, on this one computer. About three thousand were under way at once. Joining the line was the slowest step, because it counted everybody in front. I wrote down a prediction and removed the count. Alone, joining became forty percent faster. In a whole crowd it did not, so that prediction was wrong. The wait had moved to the row that gives out the numbers, and that is what I would look at next. |
| 3:40 | [The log that fell behind](INCIDENT.md#2-the-log-that-fell-behind) | This one was not planned. A test ran longer than usual, and spectators were twenty seconds behind. The database had made its plan while the tables were empty and kept it. The first repair fixed what the test had complained about. Measuring again showed that booking had the same problem, and nobody had noticed. |
| 4:10 | [The limits](LIMITS.md) | What it does not show: one computer, one database, synthetic payments. If the only disk is lost, the sales are lost. No real phone and no real screen reader yet. An AI wrote the code with me, and I can tell you what I checked and what I can change. |

The last sentence is only yours to say if it is true. Question 11 of the [study sheet](STUDY.md) is about it.

## If somebody asks

If somebody asks "what if it crashes?", scroll to **When a program dies mid-sale** and open the first story. Or kill a real worker in front of them, on a throwaway database, in about 15 seconds:

```powershell
node scripts/rush.mjs recover
```

If somebody asks "what if I click twice?", or wants to break something themselves, scroll to **Break it on purpose**, choose **Mara presses Pay eight times** and press **Run it live**. It takes a second. **The payment worker is killed** takes about ten: a real process is ended with a payment in its hands. Open **Which programs took part** to see who had something to do with it. The same thing as text:

```powershell
node scripts/rush.mjs drill worker-restart
```

If somebody does not believe that the order matters, scroll to **You decide who goes first** and let them press the buttons.

If somebody asks "what about a thousand people?", scroll to **12 people. 5 seats. One line.** and press **Open the doors**. The yellow bars form a staircase: nobody is called before the person in front. Aiko tries to go around the line and is refused. The same thing as text:

```powershell
node scripts/rush.mjs line
```

If somebody asks "and a real crowd?", scroll to **200 buyers. 80 seats.** and press **Send 200 buyers**. It takes about ten seconds. Every square at the end is one buyer, compared with the database. The map fills up while people book, and a line below it says how many milliseconds each change needed to get there. Click any seat for its story. Press **Stop the run** in the middle of the next one: the verdict says what is missing. The same thing as text:

```powershell
node scripts/rush.mjs audience
```

If somebody asks "and a full house?", run `replay` as below, choose **Full house, 1,500 buyers** and press the play button under the map. It shows a recorded sale of all 1,000 seats at its real speed.

If somebody asks "how would you notice?", scroll to **Watch it run** after a crowd. Click a yellow dot: the bars show the two seconds in which the provider said nothing. Then press **Open seat**.

To let somebody look alone, press **Take the tour, about a minute**, or send them a link that ends in `?tour=1`. It has four stops, starts nothing by itself and works without any service. The second stop pauses at the step where the database decided.

If somebody asks "and who checks the checker?", damage a real sale in 23 ways on a throwaway database and watch each one being noticed, with its reason. It takes about half a minute:

```powershell
node scripts/rush.mjs corrupt
```

Or let them pick any fault from F01 to F24. `scenario --list` names them:

```powershell
node scripts/rush.mjs scenario F10
```

If somebody asks "who says these recordings are real?", open **About this recording** and press **Check it again in this browser**. Then press **Copy link to this moment** and open the link in another window: it shows the same moment and the same seat.

If somebody asks "how much can it take?", open [BENCHMARKS.md](BENCHMARKS.md) and say what was tried: 10,000 scheduled buyers within 30 seconds on one computer, about 3,000 under way at once, never "10,000 at the same time". The part worth telling is the prediction that was wrong. A small measurement of about a minute:

```powershell
node scripts/rush.mjs bench
```

If somebody has only a phone or only a keyboard, that is fine too. Press Tab once for "Skip to the content", or open **Sections** at the top.

Without the service, `node scripts/rush.mjs replay` serves the same page from recordings at http://127.0.0.1:8099.
