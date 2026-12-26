# 13. Six fixed experiments, and only one program that may kill

**Status:** accepted, P12.

**Question.** How can a visitor break a sale with a button, really break it, and neither harm anything else nor be shown a result that was decided beforehand?

**Decision.**

- **A name is all that can be chosen.** [drills.json](../../contracts/drills.json) lists six experiments with their words, inputs and time limits. The service and the page both read that file. An address, a program, a delay or an amount in the request is an error, not an option.
- **Every experiment makes a sale of its own** with one seat. One runs at a time, together with the crowd and the race, and the next may start a second later. That limits what a stuck button can do.
- **Stop means tidy up, not cut off.** Whatever has begun is finished: held seats are given back, payments are settled, a killed worker gets a successor. A stopped experiment promises nothing, and the page says that nothing was proven.
- **The booking service cannot end a process.** A separate program, the [harness](../../internal/harness/harness.go), starts and kills one worker: the one it has started itself, from the file next to it. It listens only on this computer and wants a secret. The worker it kills belongs to a crew called "spare", which only gets payments of this one sale. The worker that serves everybody else never takes them, and is never touched. It runs without a window: on Windows a window would appear on the screen, and closing it would end the worker.
- **The story is read, not remembered.** The experiment writes down only what it did itself, such as cutting a connection. Everything else comes from the rows in both databases afterwards. The two clocks are matched through requests whose sending and answer frame a decision, and the remaining error is in the record.
- **The first promise is always that the trouble really happened.** Without overlap, a hundred claims prove nothing. If the approval was not late, "Jonah keeps the seat" is no result. "As promised" needs every promise and the separate check.
- **The map of programs counts traces.** A program is lit if the evidence of this run contains something it did, with the number beside it. Redis is never lit here, because these sales have no waiting line.
- **The lab is a model and says so.** Two buyers, one seat, pure functions in the browser. It lists every possible order of events: 6 without protection, 4 of which sell the seat twice, and 14 with it, all of which end with one order. A unit test tries them all. It links to the test that asks a real database.

**Without services** the same buttons play recordings, each with its name. The gate makes them on a throwaway stack, and the site refuses to build with one that did not end as promised.

**Costs.** One more program to run, and one more column on runs and workers. The spare worker's claim on a payment lasts 3 seconds instead of 15, so that nobody waits long for the second one. The experiment with a hundred buyers uses a hundred connections of this computer for a moment.

**Limits.** With Docker Compose there is no harness, because a container that can end others would need access to Docker itself. That experiment then says so and offers its recording. If the booking service itself is killed in the middle of an experiment, nobody tidies up at once: holds and payments then end by their own deadlines, and the harness ends its worker after a minute.

**Reconsider when** experiments should run on a public server. They must not run there as they are.
