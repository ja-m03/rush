# 17. Measure, predict, change one thing, and keep the prediction that failed

**Status:** accepted, P16.

**Question.** How much can this computer serve, what limits it first, and does fixing that limit help the people in the line?

**Decision.**

- **Two generators that never run together.** `sim` plays 10,000 whole journeys and has its own checker. k6 sends one kind of request at a fixed rate with at most 400 workers ([load/rush.js](../../load/rush.js)). It counts what it could not send. A rate that waits for answers would hide exactly the moment in which the service falls behind.
- **Each run has a stack of its own** and leaves a folder in `evidence/benchmarks/runs`, also when it fails. It is written under another name first, renamed once, and never opened for writing again. The report compares every file with its digest and lists every run.
- **The ladder changes one thing.** `rung-2500` and `rung-5000` are `release` with fewer people: the same 1,000 seats, 30 seconds, line and limits.
- **The prediction was written first**, with the reason that would make it wrong ([prediction.json](../../evidence/benchmarks/prediction.json)). The report says "wrong" as readily as "right", and a gate exchanges before and after to make sure of that.
- **The version before is not a switch in the program.** `go build -overlay` swaps one file ([admission.go.txt](../../load/before/admission.go.txt)) while compiling. So both versions share everything else, and the shipped program contains neither a flag nor old code. The gate checks that only `Join` differs.
- **The change.** Whoever joins was told how many are ahead by counting them, up to 2,500 rows for every newcomer. Everybody who waits is ahead of the newest ticket, so the row that gives out the number already knows. The count and one more lookup are gone from joining. Asking later still counts, or uses Redis.
- **The checker had to become faster to say anything at all.** It compared everybody in the line with everybody, and gave up on 10,000 buyers after two minutes. It now looks at each ticket once. The old, literal version stays in [a test](../../internal/verify/queue_test.go), and both must agree on 400 random lines, most of them broken.
- **Heavy runs need a yes** (`--heavy` or `CONFIRM_HEAVY=1`), 8 logical CPUs, 6 GB of free memory, and the normal stack stopped. Only disposable stacks on 127.0.0.1 are accepted, and k6 refuses other addresses itself.

**What came out.** Alone, joining serves about 40% more people a second. In a whole crowd of 10,000 the time to join did not get shorter, in two comparisons. The numbers and the reason are in [BENCHMARKS.md](../BENCHMARKS.md).

**Why the change stays.** It removes 6 seconds of database work from every such sale, sends fewer people away at the door, and makes the program simpler. It is kept for that, not for the time to join.

**Not done, on purpose.**

- *Commits that do not wait for the disk.* They would make joining much faster, and a crash could then take tickets away from people who already have a number.
- *More places at the door.* Four joins at once protect the connections that buyers need. A sabotage of P08 shows what happens without that.
- *Planning once instead of each time.* A third of the database's statement time is planning. The setting is there because plans made for an empty table stay bad for a whole sale. Changing it needs statistics during the sale, and an experiment of its own.

**Limits.** One computer, everything on it, three runs for each number. Between two sets of runs the same program differed by more than some of the effects, so only differences inside a set mean anything.

**Reconsider when** the API and the database are on different computers. Each join makes several round trips while it holds the row, and then those would cost more than anything here.
