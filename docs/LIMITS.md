# What RUSH does not show

Written for somebody who wants to know where the claims end.

## Outside its scope

- **Real money and real customers.** Payments are synthetic, buyers are programs, the venue is invented. Nobody has used this to sell anything.
- **The loss of the database.** There is one PostgreSQL with one disk. If the program or the computer dies, what was committed is still there. If the disk is lost, so are the sales. A second server, backups and moving to another one are not built.
- **People who mean harm.** Sessions are random tokens for a local demonstration. There is no login, no protection against bots, no limit for each visitor. One person with two accounts gets two places in the line.
- **More than one venue, one price, one seat for each buyer.** No groups, no exchange of tickets, no refunds after a sale.

## Measured in one place only

- One Windows 11 computer with eight cores. Load, services and database share it, over loopback. On another one the numbers will differ, and [BENCHMARKS.md](BENCHMARKS.md) says why.
- 10,000 scheduled buyers is the most that was tried. That is not 10,000 people at once: about 3,000 were under way together, with at most 64 requests.
- How late spectators see a change was measured with the clocks of one computer. Somebody far away sees it later.
- Docker ran here only. GitHub runs the database tests and a small sale on another Windows computer, and on Linux the Go unit tests, the build and the finished page. A green check there allows up to three tests to run out of time at first, if each then passes three times on its own. The gates on this computer allow none. The services with a database are untried on Linux outside containers, and everything on macOS.

## Not tried at all

- **A real phone, a real screen reader, a real Safari.** Sizes, keyboard, names and contrast were checked by programs in Chromium, Firefox and WebKit. That is not the same as somebody using it.
- **Publishing.** The workflow for it is written and has never been started.
- **Another person following the instructions.** They were followed word for word in a clean copy, by a program.

## Known and accepted

- A buyer who pays is told "started". The seat is theirs when the payment is approved, and the money is collected a moment later.
- If the worker dies in between, a sale waits up to 15 seconds for the next one.
- After twelve failed tries a payment is given up and named as unresolved. A person has to look at it: `node scripts/rush.mjs reconcile <run>`.
- For up to about a second after its deadline, a seat can still look taken. Somebody who asks for it in that second gets it.
- Without a worker, seats are sold and pages stand still.
- One API program serves 200 spectators. More are told to come back.
- PostgreSQL plans each query anew, which takes about a third of its time in a crowd of 10,000 ([why](INCIDENT.md#2-the-log-that-fell-behind)).
- On a simulated slow phone, a recorded sale of 1,000 seats drops many frames.
- The digests of a recording find accidents. They are no signature: whoever changes everything consistently has made another recording.

More details for whoever works on it are in [BUILD_STATE.md](BUILD_STATE.md#limits-a-reader-could-trip-over).
