# 10. A frozen crowd that cannot leave this machine

**Status:** accepted, P09.

**Question.** How does RUSH show a whole sale, with people who browse, wait, change their minds, forget, fail to pay and retry, so that the result can be repeated and nobody has to be believed?

**Decision.**

- **Write the crowd down first.** A generator with a fixed name, `audience-1`, turns a seed into a file: who comes, when, for which seats, how patient, how they behave, what the payment service will do to them, and when the run must end. The six files are committed and a test pins their hashes. The simulator does not start if the service loaded a file with another hash, and the hash is compared again afterwards.
- **Intent, not outcome.** The file says what people want. Who gets a seat is decided by the run and differs between runs.
- **Arrivals do not wait for the service.** Everybody starts at their planned time. If too many are under way, the next one is dropped and counted. A generator that quietly waits would hide an overload.
- **One ending each.** Every buyer gets exactly one of fourteen endings. Four of them (`failed`, `interrupted`, `never_started`, `dropped`) mean that the plan was not carried out, and any of them makes the verdict `INCOMPLETE`.
- **Two accounts of the same run.** The simulator knows only what came back over HTTP. `verify audience` is another program with read-only access to both databases. It compares order, seat, ticket, holds and refusals for every single buyer.
- **This machine only.** Addresses must be loopback, and the address is checked again at the moment of connecting, so a name, a proxy setting or a redirect changes nothing. There is no option to allow more. The page can choose nothing but `smoke`.
- **Ways to end it.** A limit on buyers and connections, a deadline in the file, a stop button, Ctrl+C or a stop file. After a stop nobody new starts, open requests may finish for up to ten seconds, and held seats and places are given back.
- **Large crowds need a yes.** `show` and `release` run only with `--heavy`, and only with enough processors and free memory.

| Preset | Buyers | Seats | For |
| --- | --- | --- | --- |
| duel | 2 | 1 | the smallest race |
| collision | 100 | 1 | many buyers, one seat, no line |
| smoke | 200 | 80 | every kind of behavior in a few seconds, also behind the page's button |
| soak | 100 | 40 | small sales in a row, with a time budget. Also the smallest crowd, for small machines |
| show | 1,500 | 1,000 | a crowded front section, `--heavy` |
| release | 10,000 | 1,000 | 10,000 separate intents over 30 seconds, `--heavy`, measured in P16 |

**What the numbers mean.** `peakInFlight` is requests open at once, `peakActors` is buyers present at once, `called` is different buyers who got a turn. None of them is the number of planned buyers, so 10,000 intents are never called 10,000 concurrent users. Service time starts when a request is sent. Waiting for one of the generator's own connections is reported separately, and refusals have their own percentiles, because they are faster than sales and would flatter them.

**Alternatives.** Random behavior during the run is easier to write, but a failure could not be repeated. A load tool such as k6 sends more, but does not follow one person through a line, a hold, a payment and a retry. It is planned for P16, for load alone. Running the crowd in the browser would mix drawing with load.

**Cost.** The seeds repeat what people want, not the timing of the operating system, so two runs of one file end differently. Changing any rule of the generator needs a new generator name and new files.

**Limits.** Buyers, service, worker, provider and database share one computer and compete for it. The page's button runs its crowd inside the API process, over real HTTP but in the same memory. `rush audience` uses a process of its own.

**Reconsider when** the generator, not the service, becomes the slowest part. `latestStartMs` and `queuedP95Ms` show that.
