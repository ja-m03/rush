# Engineering journal

Findings from real runs. AI-assisted entries, see [AI_USAGE.md](../AI_USAGE.md). Personal commentary is left to the owner.

## 24 December 2026

**Does the double sale need a barrier?** Predicted that unforced races would oversell sometimes. 300 of 300 did (`rush gate p01`). The rival's read finishes well before the first commit reaches disk. The barrier makes the demo deterministic, it does not create the fault. Open question: the rate when arrivals are spread out instead of released together.

**Can the "one winner" test be fooled?** Yes, by a mutex or a pool of one connection. The added test holds the seat row from outside and requires the rivals to be blocked in PostgreSQL at the same moment. `rush mutate` confirms it fails for both cheats.

**What if the row lock is removed?** Predicted two holds. Wrong: the unique index refused the second. The losing buyer got a server error, so the run is judged incomplete. The constraint protects the seat, the lock provides the clear answer.

**Doctor stopped without a message.** The port probe listened on the same port the liveness request was calling, and each waited for the other. Now it asks who is there first.

**Superuser tests failed to sign in.** The test helper replaced the superuser's password with the synthetic one. Fixed in `internal/testdb`.

**Accessibility scan failed at every width.** The race area was outside the main landmark. Fixed in `web/src/components/Race.tsx`.

### Phase 04

**Does a request that waited use the right time?** Mara's cancellation and Jonah's claim both started before the deadline and got the seat row after it. Both were judged by the later time ([timeline](../evidence/expiry-race/timeline.txt)). With `now()` in place of `clock_timestamp()`, the cancellation of an expired hold succeeds.

**A hold on one seat can block a claim on another.** An overdue hold still occupies its buyer's place in the one-hold index. Closing it needs a second seat lock, and two buyers swapping seats then deadlock unless the rows are locked in a fixed order. Skipping the second lock did not avoid that: the two inserts waited for each other inside the index instead.

**Can a sweeper that is late remove a new buyer's hold?** Two sweepers chose six overdue seats and then queued behind a lock, together with six new buyers and six late cancellations. Each old hold ended once and each new buyer kept the seat. When the code was changed to trust the sweeper's first look, the `expired_after_deadline` constraint refused the write before a test assertion could.

**The verifier could only judge the present.** It counted active holds, so a run would have become "incomplete" as soon as its hold expired. It now compares the time spans in which holds were good, and finds overlaps after the fact.

### Phase 05

**What is left after killing the payment service mid-request?** Predicted a mix, and the first version of the check did not show one. It sent 400 requests at once, and all of them had finished before the kill landed: only replies were lost. The gate's own attempt count gave it away. With a window of 64 open requests, three runs left 57 to 60 without a reply. Of those, 36 to 41 had taken effect and 19 to 21 had not. The caller cannot tell the two apart, which is why the client says "unknown".

**A lookup could accept the wrong answer.** The client checked that an answer matched its key, but a lookup never said what kind of operation it meant. A capture's reply would have passed for an authorization's. The caller now states the kind.

**A test hung instead of failing.** Go's server notices that a client left only after the request body has been read, and a fake server in the client test never read it. The real provider reads it first. Database test runs now stop after 90 seconds.

**Unrelated tests failed with 503.** The new package pushed the shared test cluster past 100 connections, and its log said so. The test cluster now allows 300. Services still get 100.

**Two tests failed only on a busy machine.** A provider test failed once in a full gate run, then passed three times alone. Running four suites at once brought it back, and with it F07 from P04. Neither was a product fault. The provider tests used a client that gave up after 700 ms, and it reported "unknown", as it should. F07 used a 1-second hold that had already expired when the request arrived. Clients in tests now wait 15 seconds, except in the test about silence, and F07 uses a 3-second hold. Both then passed two rounds of the same load. Output of failed gate steps is now kept in `.data/logs`.

**A third rare failure was a real bug.** One gate run in several lost the reply to an oversized request: the caller saw a reset connection where a 413 should have been. Go keeps such a connection open briefly so the refusal can arrive, but only if `MaxBytesReader` receives Go's own response writer. RUSH passed its logging wrapper, so Go never knew. With a caller that is still sending, 20 of 20 refusals were lost. Passing the original writer fixed all 20, and [a test](../internal/httpkit/httpkit_test.go) now keeps it that way. The bug was older than P05. Rerunning until green would have hidden it.

### Phase 06

**Can a late approval take a seat back?** Mara's payment ran out, Jonah bought the seat, and then Mara's approval arrived ([timeline](../evidence/payments/late-approval.txt)). It was voided and Jonah's seat did not change. A test repeats this while Jonah's sale is at each stage: holding, paying and sold. When the check "is this still our reservation?" was removed, that test failed.

**Two sabotages went unnoticed at first.** The first P06 gate run failed because two broken versions passed their tests. Letting two workers pick the same job did no visible harm, because PostgreSQL checks the row again before the second update. What really breaks is that workers queue behind each other, so the test now keeps one job locked and requires the rest to move on. The other sabotage made the verifier overlook an unpaid order. No test had ever removed the money from both databases, so one does now.

**A correct callback was refused.** A "not decided yet" message about a capture names no authorization, and the first version of `Settle` compared that field anyway. It is now compared only for final answers. The out-of-order test found this.

**A longer story broke the page.** Payment adds five steps to the winner's list, which pushed the playback controls off a 1440 by 900 screen. All automated checks still passed. A screenshot showed it, and now a browser test does too.

**A misleading number.** The page said "the real race took 152 ms" for the protected run, against a few milliseconds for the unprotected one. Most of that was payment. It now times only the race for the seat, in both runs.

### Phase 07

**Can a sale survive the worker being killed?** Real worker processes were killed at four moments with four payments each ([stories](../evidence/recovery/stories.txt)). In every case the next process finished the same payment under the same key, and the rows stored before the kill were still there unchanged.

**What the crash costs is time.** With normal settings, a sale whose worker died before asking for the money waited about 15 seconds, the length of the lease. A sale whose payment had already been approved was finished by the provider's repeated callback about half a second after the kill.

**Two sabotages went unnoticed again, for opposite reasons.** One let an old worker hand back a job it had lost. The test tried this only after the job was finished, when another rule already refuses it. It now also tries while the second worker still holds the job. The other marked a payment as done when its tries ran out. That one did no harm: a database constraint rejected the write, and the expired lease then marked the payment correctly. The sabotage now gets past the constraint, and the test catches it.

**Caught for the wrong reason.** The first fix to that test asked for the job too early, so it failed with or without a sabotage and looked like a success. The printed reason gave it away. A sabotage result means nothing unless the same test passes on the real code, which is why the gate runs the tests as well.

**A kill that proved nothing.** One step kills a worker under normal settings and expects the provider's callback to finish the sale. In one gate run the sale was finished 33 ms before the kill: the callback had reached the doomed worker first. The step passed anyway, because it only had an upper limit. The worker now dies while it is taking that callback in, so the next worker has to receive it again, and the step refuses a sale that was finished too early.

**A deadlock test that relied on luck.** Rerunning the older gates showed that a P04 sabotage, two seats locked in the wrong order, was no longer noticed. The test let both requests go at the same instant and hoped they would interleave. It now releases the two seats one after the other, so the wrong order collides every time.

**A frozen worker that was not frozen.** In the first version of the late-return story, one payment stood still while the rest of the same worker carried on and took its own job back. The check that two different processes were involved failed. The test worker now has a single slot, so freezing it stops all of it.

**The tests became slow.** Each test drops its private database, and PostgreSQL flushes everything to disk for each drop. With more tests, those flushes queued up and the main package went from 14 to 47 seconds. The databases are now dropped together after the tests. The tests themselves still run with normal durability settings.

### Phase 08

**Is Redis worth it here?** Predicted a small gain everywhere. Measured, it depends on the length of the line ([numbers](../evidence/position-cache/measurement.txt)). With 100 people waiting it gained between 1% and 11%, which changed from run to run. With 10,000, PostgreSQL alone manages about a third of the requests, because it counts everybody in front each time. Redis therefore stays optional, and only the count comes from it.

**What happens to the line when Redis dies?** Nothing, apart from who does the counting. A real Redis process was killed under a line of several hundred people. PostgreSQL answered the next request, more people were called while Redis was gone, and an empty Redis was filled again ([gate P08](../evidence/gates/p08.json)).

**Who gets the seat when time runs out while waiting for it?** Somebody asked for a seat with a valid grant, but the seat's row was busy until the grant had ended. They are refused, by the same rule as for holds: what counts is the time of the decision. Meanwhile the dispatcher skips only that person's place and calls the next one for the others.

**An overload test that tested Windows.** 318 connections opened in the same instant were refused by the operating system before the service saw them. The test now uses a smaller door, and the gate lets 500 connections arrive over half a second against the real limits.

**Three sabotages went unnoticed at first.** Two of them made the test wait forever for a refusal that never came, so it hung instead of failing. It now gives up after three seconds. The third removed the verifier's check for people who were passed over, and other checks failed in its place because the damaged data was wrong in two ways. The damage is now exact, so only that check can find it.

**A turn that ended during the payment.** On a busy machine one buyer needed longer than their 1.5 seconds to pay. They got the seat, as intended, but the ticket had lapsed, and a test expected otherwise. The test was wrong. So was the page: for that moment it would have told a paying buyer to join the line again. It now says that the seat stays theirs.

**Did somebody get past the line?** In one gate run Aiko, who goes straight for a seat without waiting, got it. That would be the worst fault this phase can have. The client had stopped at the surprise, so the verifier never judged that run, and its data was gone. Under heavier load the same thing happened again, this time with times written down: Aiko was called in the right order, and the request arrived 234 ms after that. It was a valid claim, and the verifier agreed in all four repeats. The mistake was in the simulated crowd, which was sure to be early. It now accepts such a claim only if the service can show that the turn came first, and calls anything else a jumped line. With the grant check removed from the service, the scenario still fails.

**An old test that needed a fast machine.** The same load broke a P06 test. Its second buyer had one second to pay and missed it, so there was no order left to protect. The buyer now has three seconds, and the test stops at once if its own preparation failed.

**Two mistakes on the page.** The chart said that somebody "arrives after 1.54 s" although they had been turned away at 0.53 s. The page used the time of the ticket, not of the first attempt. A screenshot showed it. And the time slider stopped 25 ms short of the end, so nobody could get back to the final picture. The live browser test pressed End and found the last buyer still shopping. The first fix was not complete: with a later recording the slider stopped 0.9 ms early, because the browser rounds a value to the nearest step. A test now tries five different ends.

**Twelve extra presses of Tab.** Each person in the line was a separate stop for keyboard users. An older test, which walks the page with Tab, no longer reached the evidence button in 25 presses. Its limit was left alone. The list is now one stop, and the arrow keys move inside it.

### Phase 09

**Can 200 people be accounted for one by one?** Yes. The simulator writes down what each buyer saw, and another program compares that with both databases ([recording](../evidence/recordings/audience-smoke)). To see whether the comparison is worth anything, a test falsifies the journal of a real run in ten ways, one at a time: another order number, a sale kept quiet, a buyer missing, a buyer listed twice. Each one is found.

**What does a stopped run look like?** It says `INCOMPLETE` and names what is missing: how many never arrived, how many were cut off, and what was still open at that moment ([recording](../evidence/recordings/audience-stopped)). A little later nothing is open any more, and the verdict is still `INCOMPLETE`. Cleaning up does not bring the lost buyers back.

**The first crowd had it too easy.** With 40 places to shop, all 186 people who joined got a turn. Nobody lost patience and nobody was turned away. That run passed every check and left two kinds of ending untested. The sale now has 20 places, and both happen.

**A picture that miscounted.** For the stopped run the page said that 90 people had left without a seat. Only 15 had. The simulator had moved the 75 who were cut off to the same place. The total was right, so no check complained, and a screenshot showed it. Simulator, page and tests now all insist that the last count matches the endings.

**32 people in a line for 30.** The page showed this during a live run, next to a check that found no fault. Both were right. The page counts what buyers know, and somebody who has just been called still believes they are waiting until they ask again. The database never held more than 30. The page no longer prints the limit beside that count and explains the difference.

**A long way around.** The keyboard test went from the race controls to the evidence button by pressing Tab through the whole page and around again. Every new section made that longer, and this one made it more than 25 presses. The button is right before the controls. The test now goes backwards, as a person would, and allows 8. The same test also found an empty announcement area for screen readers on the static page. It is gone.

**The test stand was not ready.** The first crowd tests ended with "not everything is running". The test's payment provider had been started without the version of its database, so it called itself unready. No earlier test had ever asked. The simulator asks before it sends anybody.

**An old test that expected Redis to be fast.** With the crowd tests running beside it, one read from Redis took longer than its limit of 200 ms. PostgreSQL answered instead, with the right positions, exactly as designed. The test failed because it wanted every answer from Redis on the first try. A wrong position still fails at once. A slow one now has three updates to recover.

**The new tests broke old ones.** The first full round of gates stopped at P02: three tests about payments failed. The service had answered "too busy, retry", or an answer took too long. Nothing was sold or paid wrongly. The load came from the new tests. Four of them play a whole sale with a crowd, and they ran at the same time as everything else. They now run first, on their own, and the suite became faster although it does the same work.

**A sabotage that proved nothing.** One of thirteen broken versions was reported as missed. It did not compile, so no test had run. The harness counts only a failing test as caught, which is why this showed up as a miss and not as a success.

### Phase 10

**Can an event get lost between the database and the page?** With the obvious design, yes. Each event gets a number before it is committed. In a test with the real booking service, one claim takes the lower number and has to wait, while a later claim finishes first. A reader that remembers the highest number it has seen never shows the first one. One of the sabotages builds exactly that reader, and the test catches it. RUSH uses a list of what is still to be shown instead ([decision 11](decisions/0011-event-stream.md)).

**A log that fell behind.** The first version passed its tests. Then the test for slow spectators was changed to book ten seats at a time, to make it faster, and it failed. After 25 seconds, 47,770 of 50,280 changes were still waiting to be shown. PostgreSQL had planned its queries while the tables were almost empty and kept those plans, so every new event cost a walk through the whole sale. Measured side by side for nine seconds of heavy booking:

| | oldest change not shown yet | bookings and cancellations per 1.5 seconds, first and last |
| --- | --- | --- |
| kept plans | 7.8 s | 3,242, then 2,004 |
| new plans for the projector only | 0.01 s | 3,326, then 1,566 |
| new plans everywhere | 0.01 s | 2,782, then 3,052 |

The last column was a surprise. Booking itself had always become slower during a long sale, and no earlier test was long enough to show it. These are single runs on one machine, not a benchmark.

**A lock that nobody had asked for.** The table with the spectators' view had a foreign key to the seats. To check it, PostgreSQL locks the seat, so somebody who only watches could have held up a buyer. The key is gone. A test locks every seat and requires the projector to finish anyway.

**A test that read the wrong run.** The first browser test for lost messages waited for "All 200 accounted for". The recorded run already said so, and the test went on before the live one had begun. It noticed only because it also counts the messages it was supposed to lose. It now waits until nothing on the page is from the recording.

**41 sold, 39 got a seat.** The new row of seats stands under counts of what buyers know. When a run is stopped, some seats are booked whose buyers have not heard yet. Both numbers are right. The page now says why they differ.

**Two events short.** With the race detector running, the healthy spectator in the F17 test ended with other seats than were booked. That would have been a lost event. The test had told them to leave before it had counted the last sale, so they went two events early. The order is now fixed.

**A gap that the test could not see.** One of ten sabotages went unnoticed: events that arrive while somebody joins were no longer fetched. The test's late spectator read past that moment by accident. They now arrive exactly at the old end of the log, and the sabotage is caught.

**A gate that ended without a result.** The gate's own spectator waited for a closing message after its connection had failed. Node sends only an error in that case, browsers send both. Nothing was left to wait for, so Node ended the whole program and left a throwaway database running. The spectator now accepts either.

**Squares that lagged behind their own count.** A screenshot in the middle of a live sale said 52 sold and showed six filled squares. The browser pane was hidden, and a hidden page does not advance fades. In a visible browser the squares were only 160 ms late, but the page says next to them that changes arrive within some 30 ms. The fade is gone, and a browser test compares the count with the squares that look sold.

### Phase 11

**A sale too long to catch up on.** The recording of 1,500 buyers failed at first. A spectator who joins late may catch up on 2,000 changes, and this sale had 2,891. The limit is right, because it protects the service. The recorder now watches from the first moment, like anybody who came early.

**Evidence that knew where it was made.** Times in a seat's history ended in "-05:00", the time zone of the development machine. They were correct, but a recording should not tell where somebody lives, and the same run would have looked different on another computer. All times now come out in UTC. A sabotage puts the zone back, and a test notices.

**A box larger than its seat.** One browser test clicked "just beside" C-08 and nothing was chosen. The page was right. The browser's box around a seat includes generous room for its outline and is about half as large again as the seat. The same mistake had made another check too easy, the one for seats being large enough to touch. Both now measure the seat itself.

**Drawing what never changes.** At the size of a phone, with the processor slowed four times, 57 percent of the frames were dropped while a sale was played. The suspect was the map. The profile and the code said something else: for every frame the page also rebuilt 1,500 marks for the buyers, a table and the lines of the chart, none of which depend on the moment. They are now drawn once. Hiding the map completely brings only a few more frames, so the map stays SVG ([decision 12](decisions/0012-venue-map.md)). The slowed phone still drops many frames, and the numbers are in the gate.

**Names of the wrong crowd.** Buyers have the same numbers in every run. When a second crowd was sent, the inspector could have shown names from the run before it. While a crowd is under way it now shows only numbers. The names come with the finished run.

**A gate that failed for a good ending.** Halfway through the full round, P06 failed: in the waiting room, nobody's turn had run out. One of the twelve people, Jonah, is called up and never comes back. The test wanted his turn to end by time. On a busy machine the five seats can be sold before that, and then his turn ends as sold out, which is right. Repeating the scene about 420 times showed it four times, each with the times to prove it. The test now accepts that ending only if the last sale really came before the end of his turn.

**Another failure behind it.** The same repetitions also found the service answering "too busy, retry" on a machine that had almost nothing to do. The database had no slow query and no lock to show for it. Its log of connections did: some took over two seconds to open, and the service gives up after two. Each time, PostgreSQL was in the middle of a checkpoint, a routine flush to disk. Every test has its own database, so one flush had 146,457 files in it and kept the disk busy for almost six minutes. A real sale has one database. The test cluster now flushes less often, while every commit is still written to disk at once. Afterwards the scene passed 240 times out of 240. Before, three of 420 had failed.

**A race in the test, not in the service.** The test for a spectator who stops reading failed under the race detector. It read a counter while the thread that fills it was still running. One such race marks every test that runs at the same time as failed, so the report looked far worse than it was.

### Phase 12

**The invisible slider.** The first screenshots of the experiments had no slider between the buttons and the clock, and the page could be pushed sideways by hundreds of pixels. An older style hides the round buttons of a choice list, and it matched every input inside, also the slider. No unit test can see that. The browser test now asks whether the slider is visible and the page fits.

**Everything went right, and the check said "incomplete".** Two of the first experiments ended with one order and one payment, and still the separate check did not confirm them. It wants proof of a rival for the seat, and Jonah had never tried. The check was right: a sale without a rival does not show that a rival is refused. Jonah now tries in both.

**Too quick to be stopped.** The gate wanted to press Stop at the moment the worker is killed. That moment lasts about ten milliseconds, and the gate looked too seldom, so the experiment ran to its end. Go tests stop at each sentence without looking at a clock. The gate now accepts any moment after the kill.

**The page grew, and old tests lost their way.** The first full round stopped at P03. Older browser tests looked for "the" switch or "the" button that ends in "live", and there were now two of each. They look inside their own section now. One failure among them was real: a new link had made the menu at the top 44 pixels too wide for a window of 720, which is what a visitor sees at double zoom. The new section had been tested at 1440, 768, 390 and 320 pixels, and all four were fine. Menu links other than the first now disappear below 800 pixels.

**Sabotage aimed at an empty spot.** The rule that test clients only talk to this machine moved into a package of its own, because two programs need it now. Two sabotages from P09 still looked for it in the old place. The harness refuses to run if it does not find the code it is meant to break, so this stopped the gate instead of passing unseen.

**Two sales in one message.** In the second round P04 failed in a test from P10, about a spectator who is too slow. It paused ten milliseconds between sales and relied on each one being sent by itself. On a busy machine the service put two into one message, as it should, and the spectator got further than the test allowed. The limit counts messages, and it had held. The test now makes the next sale only after somebody has been told about the last one, and passed 22 times out of 22, half of them beside the whole test suite. The same runs showed that this suite had grown to 82 seconds, with a limit of 90 that is meant for tests that hang. The limit is now 180.

**The right time, and still the wrong picture.** In the third round P11 failed after it had passed several times: a click on the time at which C-07 was sold led to a map on which C-07 was still being paid for. A change has two times. One is when it was decided. The other is its place in the log, which is rounded to milliseconds and never runs backwards. The button used the first, the map the second, and in this recording they were one millisecond apart for C-07. It was no rare accident either: in the full house the map shows 848 of 2,919 changes a little later than their story says, by up to 36 milliseconds. The button now goes to the moment at which the map shows the change, and a test goes to every change of every recording.

### Phase 13

**The list that was only on disk.** The first run of the exporter's test stopped with an index out of range. The recording was fine, and so was the index in it. But the index that the program printed had no files in it: the list was added to a copy. The script that makes recordings reads the printed one and would have found nothing to compare.

**A wrong name that nobody could see.** One test changes the buyer in the last change of a recording and expects the page to refuse it. This time the last change gave a seat back. A free seat has no owner, so the ending looked right and the page accepted it. Both readers, in Go and in the browser, now require that only the holder of a seat can give it up. This also made the live page stricter, and an older test, which relied on such a mistake staying unnoticed for a while, now uses one that really cannot be seen at first.

**A sold seat under another number.** The gate changes one order number in each kind of recording, once with the old digests and once with new ones. For the unprotected race with new digests, the checker said VALID. It had compared the receipts with the answers, but not the steps, and the steps are what the page plays. Now every mention of an order number in any file has to lead to a receipt.

**A sabotage that nobody caught.** One sabotaged version accepted a changed file if only its length was right, and all tests passed. Each of the test's fifteen kinds of damage had also changed the length. One of them now replaces an order number by another one, letter for letter.

**A minute for one expression.** With the race detector, the new test took more than a minute, and once a test beside it failed. A profile showed that 88 percent of the time went into a single regular expression, the one that looks for private paths and mail addresses. Plain searches now come first, and the pattern only sees the text around an "@" or a drive letter. The test takes 14 seconds, and it finds paths with a single backslash, which the old expression did not.

**What only the pictures showed.** All browser tests of the tour had passed when the first screenshots were taken. They showed a stop that said "it pauses where PostgreSQL decides" above a race that had not begun, two yellow buttons that both wanted to be the next step, and half a screen of nothing. A link that names only the stop now leads to the moment that the stop is about.

**A link into the dark.** Recordings are loaded when somebody comes near them, and the browser says when that is. In a page that is not drawn, such as a tab opened in the background, it never says so. A link to a seat then led to an empty room. A link now loads what it names without waiting for that.

**The worker that came from nowhere.** The first full round with this phase stopped at gate P12: "the killed worker had no successor". There was one. If somebody stops the experiment in the moment after the kill, the cleaning up starts another worker, so that the payment is finished. But it did not write that down, and the record of that run showed a payment finished by a process that nobody had started. Earlier rounds had always stopped a moment later. The step is now recorded, and a test stops the experiment at every sentence and looks for it.

**Seven hundred knocks on one door.** While that was being tested, another case failed once and then six times not. Run alone it failed at once: the test let seven experiments with a hundred buyers each start in the same moment, and Windows refused some of the 700 connections. The page allows one experiment at a time, and the test now does the same for this one.

**A terminal for every worker.** The next attempt failed too, in another place: the worker that takes over was gone before the payment was over. Its log said "stopped cleanly". Repeating the experiment showed it once in eleven times and then not again in 26, and 227 rounds of nothing but starting and killing were all fine. The answer was not in a log. The harness runs without a console, so Windows gave each worker a console of its own, which means a terminal window on the screen of whoever pressed the button. After hundreds of repetitions there were 328 of them, and the terminal held 6.6 GB until the computer ran out of memory. Closing such a window tells the worker to stop, which it then does in an orderly way, with exactly the lines that had been in the log. Whether a click or the terminal itself closed those two is not known. The worker now starts without a window, a test asks it whether it has one, and every program writes down why it stops.

**Tests that wait for each other.** Three tests failed because the database had not answered a new connection within two seconds, while somebody was also using the computer. Go runs as many tests at once as there are logical processors, sixteen here, each with its own database and its own crowd. It is now one per real core. The crowds inside the tests are as large as before, and the whole suite takes about as long.

### Phase 14

**A bar for something nobody had measured.** The first picture of a trace began with "Buyer asks to pay, stored and answered at once: 0.0 ms". The database only knows when the request was stored, not how long the answer took. The number was a subtraction of a time from itself. The bar is gone.

**An address that led somewhere else.** A dashboard links to the operations view by `#watch`. In a browser test at an ordinary window size the page never got there. The browser jumps before the page has its final height, and the sections above it kept growing. The page now goes there again itself. I took the links in the menu to be safe, which was wrong, as the last entry of this phase shows.

**The curves that were too small.** On the first screenshots all curves sat in the right corner, and I looked for a mistake in the layout. There was none: the axis covered ten minutes, and the service had been running for two. That is correct and useless. The axis now begins with the first thing known, and a recording opens at its busiest moment instead of its quiet end.

**A sabotage from P07 that no longer fitted.** The statement that hands a job back now also writes down how the try ended, so the condition a sabotage used to remove stood there twice. The harness stopped before running anything. Two new sabotages were caught, but by a crash and by a type error in SQL, which proves little. They now break the behavior itself, and the tests fail with the sentence they were written for.

**Two seconds is not a round number.** "Late" could have been any limit. It is the time the worker waits for one reply, so a dot above the line means one thing only: the first try got no answer. In the recorded crowd nothing lies between a fraction of a second and that line.

**Late dots only for the mouse.** The chart shows every late payment, and the list below it named the six slowest. In that recorded crowd there were 26, so whoever uses a keyboard could not open twenty of them. The list can now show all. The same look back found a browser test that expected its own payment among the first six. On a stack where a crowd had just been it was not, and the test would have stopped gate P03.

**The worker that was told first.** A full round stopped at P07, in a test from P12: in the experiment with the killed worker, the regular worker was said to have taken part, although it may not touch that sale. It had not taken up the payment. But the payment service also reports every result to the regular worker, a tenth of a second after its answer, and on a busy machine that message was stored before the replacement had stored the answer itself. With a worker slowed down by 0.3 seconds, the old test failed with the same message, and all attempts belonged to the replacement. The record was right and the test too strict. My first suspicion was the new trace lookup in the same transaction. It uses a unique index and takes about 0.3 ms. The test now allows that worker only if a message really arrived first, and requires that it never took up the payment.

**Twenty turns were not always enough.** The next round stopped at P03, in a unit test from P10. It gave the page twenty turns of the event loop to compute a digest. The digest is computed on another thread, and once it took longer. The test now waits until no digest is being computed. It passed 40 times out of 40 with eight copies running at once.

**A menu link that missed.** Gate P13 found that "How it works" no longer led there. The browser scrolls to where a section is when the link is clicked. The new section above it loads its content only when it comes near, and then pushed the target some 1,900 pixels down. This hit every visitor who used that link. Room is now kept for the new section, and after a jump the page looks again and corrects itself, unless the visitor scrolls. Eight new tests, at two widths and with four loading times, fail without the correction and pass with it.

**What only the real Grafana showed.** The dashboard had been checked against the live metrics, and every query named something that exists. Then Prometheus and Grafana ran for the first time, and four things were wrong that no such check can see.

- *Errors that were none.* A healthy crowd had 0.6 % errors. The synthetic payment service has addresses that begin with `/v1/` as well, so its failures on purpose were counted as failures of the sale. The three charts about requests now ask for the API only.
- *A late payment at the wrong height.* Grafana draws a diamond that lies above the axis on its upper edge. A payment of 2.3 seconds stood at 250 milliseconds. The axis now reaches ten seconds, each line ten times the one below, and there is a line for the slowest.
- *A red line without errors.* In a stack of areas, a class with nothing in it is drawn on top of the others. "5xx" ran along the top of the traffic. Classes that do not occur are left out now.
- *Fourteen programs nobody asked.* Grafana started one process for each data source it knows, about 1 GB of memory. All but Prometheus are switched off. The next start took 9 seconds instead of 29, though part of that may be that it was no longer the first one.

### Phase 15

**The containers ran for the first time, and four things were wrong.** Compose had been written in P00 and never been started.

- *Text without an encoding.* The database image creates its storage in `SQL_ASCII`, and the first migration stopped. The native setup had always asked for UTF-8. Compose now does as well.
- *A page that was not there.* The page was mounted from `web/out`. A build replaces that folder, and Docker went on showing the old, empty one. The page is now part of the image.
- *A network that went away.* Provider, worker and Prometheus live in the API's network, because their ports answer to loopback only. When the API's container was replaced, they kept a network that no longer existed. Compose now restarts them with it.
- *"Running" is not "answering".* `up --docker` printed the address before the service was ready. It now waits.

`rush gate containers` checks all of this on storage of its own, kills the worker's container in the middle of a crowd, restarts the database and removes everything again.

**A sabotage that got through.** Ten new sabotages, and one was missed: the checker no longer required that a seat's versions follow each other. In all my damaged sales something else was wrong too, so another check noticed it. The test now has a sale in which only a number is missing.

**A search that found something else each time.** The broken services must lead to exactly the stored files. Alone, the test passed. With the race detector it failed. When a sequence had two requests at once, the fixture answered them in whatever order the threads ran, so the same seed gave different results. The fixture now takes turns. The real service still gets both at the same moment. After that it failed always: the comparison printed the steps, and the second request of a pair was printed as an address in memory. It now compares what is written to the file.

**A result without a place.** The complete check sorts the older checks under the eight invariants. Two that exist only for crowds, "what each buyer saw" and "nothing is left open", had no place there. They still decided the verdict, but the report did not show them, so a run could have been called incomplete with every invariant holding. Now a check without a place is an error.

**A corruption the database would not allow.** One damaged sale needed a change that is against the rules, and PostgreSQL refused to store it: a constraint written long before is still at work. The test removes the constraint first. The sabotage of the late approval ends the same way: the sequence finds it because the database says no, before the model can disagree.

**A gate that wanted one more.** I had written that at least 24 kinds of damage must be noticed. There were 23, all noticed. I had counted wrong. The gate now wants exactly 23, so one that disappears is noticed too.

**An old gate about a new file.** The full round stopped at P14, which wants every image pinned by its digest. Since the containers run, four services share one image that is built here, and such an image has no digest in advance. The easy way was to let that name pass. But Compose looks in the public registry first when a service has both a name and a build, unless it is told not to, and somebody else could offer an image of that name. The service that builds it now says "build", the others "never". The gate accepts a local image only like that, and wants the images it is made from to be pinned. Five ways to break this were tried, and each was noticed.

**A check that needed luck.** The container gate had passed, and then failed at the killed worker with nothing changed there. It looked for payments whose answer had the effect "settled". Only collecting or returning money has that effect. An approval ends as a confirmed order. So the step passed only if the worker happened to be collecting when it was killed. Of 13,111 stored approvals and declines none says "settled". It now looks for the one final answer that every payment has.

**And another one that needed luck.** The next run failed at the dashboards, which had also passed before. Prometheus reads every five seconds and shows how fast a number grows, so it needs one reading from before. The crowd of 200 is over in seven seconds. When it started before the first reading, the charts had nothing to show. To be sure, one crowd was sent while Prometheus was off, and one while it was on: 8 of 21 queries had numbers after the first, 20 after the second. The check now waits for the first reading. If it fails again, it says what each panel showed, which it did not do before.

## Phase 16: how much, and what stops it first

**The checker gave up before the service did.** The first 10,000 buyers were served without a mistake, and then nobody could say so. The checker compared everybody in the line with everybody else and ran into its own limit of two minutes. PostgreSQL went on with the abandoned query for almost four. Until then the largest crowd had been 1,500, where the same query was quick. The new version looks at each ticket once. Because a faster check is worthless if it is a weaker one, the old text stays in a test, and both have to give the same nine numbers for 400 random lines, of which about 370 are broken. My first place for that test was refused by an older test: the checker's package may import nothing that knows about booking. So the test makes four small tables of its own.

**A measured bottleneck, a wrong prediction.** Joining was the slowest step, and after each join one statement counted everybody in front. The number is known without counting. I wrote down that joining alone would serve at least 25% more people, and that in a whole crowd the time to join would fall by at least 20%. The first was right (39% and 45%). The second was wrong, twice (26% longer and 2% shorter). The time that was saved is now spent waiting for the row that all of them have to change. I had even written down what would make me wrong, and it was that.

**The same program, half an hour later.** The ladder measured 48 ms for joining, the comparison before it 73 ms, with the same program. Without taking turns inside one set, I could have proven anything. So the whole comparison was repeated, and both are published.

**Half the crowd, more trouble.** The most surprising result was not looked for. 5,000 buyers waited for database connections far longer than 10,000 did. The slow line had been spreading the payments out. Without that, everybody pays at once, asks every 60 ms how it went, and slows down what they are waiting for. 2,500 buyers fell into this state once and stayed out of it twice, with the same input. [BENCHMARKS.md](BENCHMARKS.md) has the numbers.

**The setting that plans everything.** A third of the database's time goes into planning statements that never change. The cause was a line I had written myself in an earlier phase, for a good reason: a plan made for an empty table stays bad for the whole sale. It is not changed here. One change at a time.

**Mistakes in the measuring.**

- k6 has an option that turns off its summary on the screen. It also turns off the summary a script writes itself, so the first run left nothing.
- My first report of the database's work included the checker's own queries, which were half of it for a small crowd. The numbers are now read before the check begins.
- Routes have braces in their names, and my reader of metrics stopped at the first one. Exactly the interesting routes were missing.
- Every session but one was lost from the watcher's samples, because PostgreSQL prints one kind of list over several lines and the other in one.
- While the full round of gates ran, I had eight browser windows scan the page at once in another folder. Memory ran out, PostgreSQL lost its log writer and restarted, and the test browser froze. The gate of P03 failed because of me and not because of the program. The same crash was then caused on purpose on a throwaway stack: the page says "Incomplete" and names what is missing, and the next crowd is clean. The rule since then: one browser at a time beside a gate.
- The program that builds the version before has another name, so its processor time was not counted in the first comparison. It is in the second.

## Phase 17: looking at it again

**The scanner was happy with a page that could not be used.** Before anything was changed, axe found nothing at eight sizes. At 200% zoom the seat that everything is about was not on the screen. At 320 pixels no section could be reached from the top. A scanner reads names and colors. It does not know what a page is for.

**A test that could not fail.** "No button is dead" presses each kind of button and wants to see a change. It passed. Then a page with a dead button was given to it on purpose, and it passed again: a recording was still playing in another section, and its changes counted. Now everything has to be quiet first. The better test found another dead button in the real page on the same evening.

**The repair broke something else.** The clock got a fixed width so that nothing moves when its text changes. In the experiments, at 320 pixels, that made the page ten pixels too wide. The old tests of P12 noticed it, not the new ones: they press the buttons first and measure afterwards.

**What the machine looked like from the other side.** Playwright's Firefox would not start, with an error that means "a file could not be found" for a file that was there. The terminal of this session belongs to a packaged app, and what such an app writes to `AppData` is a private view of that folder. Windows looks for the parts of a program elsewhere, and there they do not exist. A copy inside the project starts.

**An arrow on top of a word.** The lists got an arrow of their own, because each browser draws a different one. On a phone it lay on the word "All": a rule for small screens made room for it, and a stronger rule took the room away again. All tests of the design had passed. It was seen in a picture that a gate had taken for something else. Now each list is measured at each size, and one of the worsened pages has exactly this mistake.

## Phase 18: packing it

**A failure that was not bad luck.** In the round after the design review, a test from P10 failed that had passed in every round before: "spectators are told when the service stops". This time one of them was not told. The connection ended without a word. The page had changed since the last round, the service had not, and the computer was busy. Running it again would have made it green.

The reason was in the service. When it stops, each spectator should hear "the service is stopping", so that the page connects again soon. A comment in the code says that this is why the connection does not depend on the life of the service. But the single message did. If a message was on its way in that moment, the library ended the connection at once. A new test makes that moment last 300 milliseconds. With the old code it fails every time, with the same words. Now a message on its way has one more second. One of the sabotaged versions is the old code.

Nobody would have lost a seat. The page would have connected again and gone on without a gap, as it does after a crash. It was still wrong, and it was found only because a test that fails once in many rounds was not simply run again.

## Phase 19: getting ready to be questioned

### A test that had never failed

**Question.** The incident report says that a test guards the repair of the slow log. Does it?

**Prediction.** Yes. Taking the setting away makes it fail.

**Command.** `node scripts/rush.mjs mutate "plans made for empty tables"`

**Result.** It passed. The test showed its 100 changes over a new connection, and a new connection makes new plans. The mistake lived in connections that are as old as the sale.

**Change.** One connection now works from the empty table to the end. 200 rows are read with the setting, 132,562 to 149,290 without it, in three tries each.

**Conclusion.** Nothing was wrong with the program, but since P10 nobody would have noticed if the repair had been removed. The test had only ever been seen to pass. The attempt to offer the change to a reader brought it up.

### Going through the demonstration

**Question.** Does the demonstration work as it is written down?

**Result.** Not at first. After the live kill of the worker, the page shows its verdict only when the steps have been played, so the script pointed at something that was not there yet. It now says to skip to the outcome. The rest is a matter of counting: 47 of 60 seconds and 275 of 300, at an ordinary speed of talking and without a person having tried it.

### Two failures in the last round, and neither was the program

**A deadline of one second.** The test for a late approval gives the second buyer one second to have a payment approved. While 26 GB of old build files were being deleted beside it, that took longer. The service did what it should: it ended the sale and cancelled the payment. The test had confused "in time" with "on a fast computer". Both tests of this kind now allow three seconds, and the sabotage they exist for is still caught.

**Three requests too many.** Gate P16 asks a generator for more than it can send, and wants every missing request to be mentioned. It found 6,003 of 6,000 and failed, because it allowed a difference of two in either direction. Too few would be a hidden loss, and that limit stays. Too many means that k6 stopped a millisecond late, and there are now ten milliseconds of room for that.

### A slower computer

**Question.** The checks had only ever run on the computer they were written on. Do they pass on GitHub?

**Result.** On Linux, at once: Go, page, evidence, the finished site. On Windows with a database, not until the third try.

1. A package of tests may take three minutes. There it needs four, because two tests fit side by side and not eight. The report also showed only the end of a long output and not the test that had failed. Both are repaired.
2. With enough time, one test of 217 failed. After a crowd had been stopped, a seat was still held 20 seconds later.

**First explanation, wrong.** Tidying up is slow there, so holds run out before they are given back. Tried with an artificial delay: the test passed. Giving back a hold that has run out clears it as well.

**Second explanation, right.** Some buyers lose the reply to their hold and ask again 150 ms later. If the crowd is stopped in between, a seat is held for somebody who never heard of it. Here such buyers had always been refused the seat, so nothing was left. On the slower computer one of them won it. With every buyer losing that reply, four seats stay behind each time.

**What it means.** The service is right: it looks for such holds every second and frees them. The tests of whole crowds started everything the service does beside answering, except for that. Now they start it too, and `TestStoppedCrowdLeavesNoSeatBehind` makes the case happen each time instead of once in a while.

### A computer that stands still

**Question.** The check passed on the side branch and failed on `main`, with the same tests. Which test is wrong?

**Result.** None of them, mostly. Of twelve complete runs on GitHub three failed, each somewhere else: Redis did not answer in 200 ms, a buyer waited more than five seconds for a row, forty connections were not open after two seconds. No seat was sold twice in any of them.

**Repaired.** The Redis test demanded that the first attempt to copy the line succeeds. The service never does: it lets PostgreSQL answer and copies again a moment later. With Redis paused for 300 ms the old test fails and the new one passes.

**Explanation.** The computer itself stops. The check now records pauses, and one of six samples taken at the same time had the timers stand still for 6.9 seconds and the disk for 8.5. It passed by luck. Here the longest pause of the disk was 0.35 seconds. Letting the winner's commit hang for seven seconds here gives word for word the failure from GitHub, two seconds do not. The runs that failed had no recorder yet, or showed no long pause: for the forty connections, too much work at once is the likelier reason.

**What was not done.** Longer time limits in RUSH would hide the pause and make real buyers wait. Taking the tests off GitHub would hide everything else.

**What was done.** On GitHub, a test that says it ran out of time has to pass three times on its own, and the check says so in a warning. That is weaker than the gates, where nothing is repeated. A real race that shows only as a timeout, and only once in a while, could get past it there.

**The same mistake here.** While the gates ran for this, P13 failed once: a menu link was 717 pixels off. The first explanation, a section that loads late, was wrong: twenty combinations of late files all ended in the right place. A recording of every frame showed the page gliding for a second and a half, resting 717 pixels off for a fifth of a second and then correcting itself. The test looked after a fixed time and hit that moment. It now waits until the page has arrived and checks that it stays. Without the correction it fails 40 times out of 40, with it it passes 80 out of 80.

### A picture that nobody could see

**What was wrong.** The film of the venue in the README did not load in Chrome. The page grew while it was being filmed, so the file began with 446 rows of a picture that is 560 high, and Chromium refuses that. The link check had only asked whether the file is there.

**What was done.** The film waits until the page lies still and stops when the size changes. The document check now reads every linked PNG and refuses this fault and damaged files. It refused the old film. The new one and the other 35 pictures load in Chromium, Firefox and WebKit.

### Two tests that depended on luck, and one that was right

**A stopwatch in a test.** On GitHub, a request that takes 20 ms was allowed 45 and took 48.9. The test wanted to show that waiting in the generator's own line is not counted as the service's time. It now holds the only connection for 100 ms itself and compares the measured times with each other. The old test failed once in 60 runs on a computer kept busy on purpose, the new one never did.

**A sabotage that slipped through.** Gate P10 lets PostgreSQL keep the plans it made for empty tables and expects a test to notice. Once it did not.

- First explanation, wrong: PostgreSQL's automatic cleanup refreshed the statistics in time. With the cleanup switched off for all tables, 2 of 20 runs still missed it.
- Second explanation, not enough: buyers who write at once make the table grow in leaps, and a large table gets a good plan. With buyers one after another, 42 of 42 runs noticed. Among the other sabotages, one of three missed it again.
- Third explanation, right: a session that sits idle while others create many tables misses too much of their news and drops all it knows, its plans too. With such a storm of new tables in another database, the test noticed 0 of 12.

The test still measures what a long sale costs. It now also asks PostgreSQL how often a kept plan was used, and that count survives. It noticed 32 of 32 times, 12 of them in the storm, and passed 32 of 32 times with the right code.

**A test that was right.** In the next round a spectator got four events twice. The comment in the code called that harmless, because the page skips what it has, and the seats shown were correct. But the page also promises that every missed change arrives once. It happened when somebody read the log to its end and then joined a room that was still a little behind. The service now leaves out what a spectator already has, and `TestWhoIsAheadOfTheRoomGetsNothingTwice` makes this moment happen each time. It fails 12 times out of 12 with the old service and passed 30 out of 30 with the new one.
