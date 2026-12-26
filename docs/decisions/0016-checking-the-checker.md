# 16. A model that disagrees, and evidence that is damaged on purpose

**Status:** accepted, P15.

**Question.** The tests check what somebody thought of. What about orders of events nobody thought of, and who says that the checker itself would notice?

**Decision.**

- **One command goes through all eight invariants.** `rush verify complete <run>` reports I1 to I8, each as `holds`, `broken` or `not checked`. New are a replay that adds up all seats after every single change, jumps to 24 places in the spectators' log, each reached in three ways (from the beginning, from the nearest remembered room, and by SQL alone), and a comparison with what `verify keep` wrote down before a restart. [complete.go](../../internal/verify/complete.go) still imports nothing of the booking code.
- **There is no success rate.** `rush verify every` checks many runs and lists each one that is not clean, with its reasons and every unresolved payment by name. Its exit code is the worst of all runs. One stuck payment among a hundred good sales gives exit 2, not 99 %.
- **A reference model says what must happen.** [internal/model](../../internal/model/machine.go) is a small state machine in plain memory. It knows holds, cancellations, checkouts, deadlines, sweeps, repeated and reused keys, leases, late and repeated answers, declines, and workers that lost their job. It shares no code with the service.
- **Random sequences are sent to both.** The real side is the booking service on PostgreSQL with the real payment provider. Only its clock belongs to the test. After every step the answer and all seats must be the same. Two requests can come at the same moment. The database may then take them in either order, but it must be one of the two. At the end the separate verifier looks at the databases as well.
- **A failure becomes a file.** A sequence that fails is made as small as possible and written to [testdata/sequences](../../internal/model/testdata/sequences). Every file there is played in every later test run.
- **The search is tested on broken services.** Four fixtures are the model with one rule broken each. The search has to find each, shrink it, and arrive at exactly the stored file. The late approval that takes a seat was found in 41 steps and needs 6. The fixtures live in a test file, and their files say that they are not about RUSH.
- **Evidence is damaged on copies.** `rush corrupt` makes a real sale on a throwaway stack, crashes its database, and damages copies in 23 ways: receipts, owners, changes, payments, attempts, deadlines, the line, the spectators' log, buyers, journals, recordings, and the input of the second checker. For each it demands the right exit code **and** the right reason. The undamaged originals must pass first.
- **F01 to F24 have one command each.** `rush scenario F10` causes one fault and writes what was seen: requests, changes, payments, the check. A scenario whose test did not run counts as failed. Runs that a test left unfinished are listed with what is missing.

**Costs.** The lease statements now take an optional time from the test. In every program it is empty and the database's own clock counts. The model has to be changed together with the rules, which is work, and the point.

**Limits.**

- The model takes the order of two simultaneous requests from what the service did. It can say "neither order explains this", not which one was fair.
- Exact deadlines are left out of the sequences, because two clocks are never equal. They have tests of their own (`TestDeadlineIsExactOnEveryPath`).
- The waiting room and the spectators are not in the model. They have their own tests and the checker.
- Without a crowd's journal nobody can know who never came. Such a run is reported as incomplete, although nothing else is wrong with it.
- Random search shows that no difference was found. It proves nothing about sequences that were not played.

**Reconsider when** a rule changes that the model does not know, or sequences stop finding sabotages.
