# 8. Killing real workers, in a build nobody runs by accident

**Context.** [Decision 7](0007-durable-checkout.md) says a sale survives any program stopping in between. Unit tests cannot show that. Somebody has to end a real process at the worst moment and compare what was stored before and after.

**Decision.** The worker calls a hook at four boundaries of every payment: job taken, provider answered, sale written but not committed, sale committed. In the normal program the hook is empty.

- **A separate build.** Only `go build -tags crashtest` contains code that reads pause instructions. The normal worker does not have it, so no setting can switch it on. The harness runs that build only on a disposable stack. [Gate P07](../../evidence/gates/p07.json) checks both.
- **A pause, then a kill from outside.** The worker stops at the boundary and reports it. The harness then ends exactly that process through the operating system. No sleep has to guess the right moment, and the worker gets no chance to clean up.
- **Every attempt is written down.** `job_attempts` records the worker, its process number and its lease in the same statement that hands out the job. A crash cannot lose that record. The verifier's check I6 fails if an answer has no attempt behind it, or if it came from a worker that had been replaced.
- **Before and after.** The harness copies the stored rows of both databases after the kill and before the restart. Every one of them must be there unchanged at the end. New rows are allowed.
- **Four names for four kinds of fault.** A killed process, a process frozen on purpose, an error returned on purpose and a cut connection never share a label, in the evidence or on the page.

**What brings a sale back.** A job is lent for 15 seconds. If its worker dies, the next one takes it when that time is up, looks the payment up under the same key, and sends it only if the provider has nothing. If the provider had already decided, its signed callback usually arrives sooner and finishes the sale without waiting.

**Alternatives.** A worker that ends itself at a chosen line tests a different thing: the program takes part in its own crash. Pause points behind a setting in the normal program would be one wrong variable away from stopping sales. Killing at random moments is closer to life, but a failure could not be repeated.

**Cost.** One more table row per attempt, and a second worker build in tests. The gate uses a 3 second lease to save waiting. One of its steps repeats a kill with the normal 15 seconds and callbacks on.

**Limits.** Everything runs on one computer, so there is one clock and no broken network between programs. A stopped PostgreSQL is tested, a lost disk is not. A worker that freezes for longer than its lease is safe because its old lease number is refused, but it wastes one attempt.

**Reconsider when** workers run on several machines, or a sale cannot wait 15 seconds for a crashed worker. A shorter lease or one that is renewed would help, at the price of more false takeovers.
