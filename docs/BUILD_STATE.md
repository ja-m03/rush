# Build state

Updated 28 December 2026. **P00 to P19 verified.** All phases of the plan are done. The source is public on GitHub since 28 December 2026. The recorded page is not published.

Source: `worktree-76658eb15be7`, a digest of the Go sources, migrations and contracts. All gates and all recordings except the unprotected counts name it. Everything up to here is one commit, because the folder became a git repository only at the end. The history of the work is in the [journal](ENGINEERING_JOURNAL.md) and not in made-up commits.

Environment: Windows 11 (10.0.26100), Ryzen 7 3700X, 32 GB, Node 22.14, Go 1.27.5, PostgreSQL 18.1, Redis 8.12.2, GCC 16.2, Next 16.5.3, Playwright 1.64 with its Chromium, Firefox and WebKit.

## Phases

| Phase | State | Check | Last result |
| --- | --- | --- | --- |
| P00 | verified | `rush smoke` | passed, 12 s, [p00.json](../evidence/gates/p00.json) |
| P01 | verified | `rush gate p01` | passed, 2 s, [p01.json](../evidence/gates/p01.json) |
| P02 | verified | `rush gate p02` | passed, 169 s, [p02.json](../evidence/gates/p02.json) |
| P03 | verified | `rush gate p03` | passed, 184 s, [p03.json](../evidence/gates/p03.json) |
| P04 | verified | `rush gate p04` | passed, 185 s, [p04.json](../evidence/gates/p04.json) |
| P05 | verified | `rush gate p05` | passed, 30 s, [p05.json](../evidence/gates/p05.json) |
| P06 | verified | `rush gate p06` | passed, 184 s, [p06.json](../evidence/gates/p06.json) |
| P07 | verified | `rush gate p07` | passed, 214 s, [p07.json](../evidence/gates/p07.json) |
| P08 | verified | `rush gate p08` | passed, 232 s, [p08.json](../evidence/gates/p08.json) |
| P09 | verified | `rush gate p09` | passed, 305 s, [p09.json](../evidence/gates/p09.json) |
| P10 | verified | `rush gate p10` | passed, 348 s, [p10.json](../evidence/gates/p10.json) |
| P11 | verified | `rush gate p11` | passed, 395 s, [p11.json](../evidence/gates/p11.json) |
| P12 | verified | `rush gate p12` | passed, 309 s, [p12.json](../evidence/gates/p12.json) |
| P13 | verified | `rush gate p13` | passed, 326 s, [p13.json](../evidence/gates/p13.json) |
| P14 | verified | `rush gate p14` | passed, 362 s, [p14.json](../evidence/gates/p14.json) |
| P15 | verified | `rush gate p15` | passed, 354 s, [p15.json](../evidence/gates/p15.json) |
| P16 | verified | `rush gate p16` | passed, 162 s, [p16.json](../evidence/gates/p16.json) |
| P17 | verified | `rush gate p17` | passed, 231 s, [p17.json](../evidence/gates/p17.json) |
| P18 | verified | `rush gate p18` | passed, 353 s, [p18.json](../evidence/gates/p18.json) |
| Containers | verified | `rush gate containers` | passed, 186 s, [containers.json](../evidence/gates/containers.json) |
| P19 | verified | `rush gate p19` | passed, 219 s, [p19.json](../evidence/gates/p19.json) |

`rush` means `node scripts/rush.mjs`. After changing Go code, run p01 to p17 in order, then `rush gate containers`, then p18 and p19, which want all the others to have passed for the same source. All of that takes about 80 minutes, and the development stack must be stopped for some of it, native and Docker. The order matters for p03: it refuses recordings made by older source. A change to the Go sources also makes the recordings of p08, p09, p11 and p12 old, and p13 refuses those.

## Resume

1. `node scripts/rush.mjs doctor`
2. `node scripts/rush.mjs release-check`
3. What is open is in the checklist of [RELEASE.md](RELEASE.md). It needs people, another computer or the owner's decision.

After a change to the Go code, a whole round records new numbers. `release-check` then names every sentence in README, EVIDENCE and INCIDENT that no longer fits, and `rush film` takes the moving pictures again.

What a change has to respect:

- [DESIGN_REVIEW.md](DESIGN_REVIEW.md) has what was found and fixed in P17, [decision 18](decisions/0018-one-page-at-every-size.md) the rules. A new section needs a name in [Masthead.tsx](../web/src/components/Masthead.tsx), a minimum height in globals.css so that nothing below it moves, and `useNear` for its recording. [design.spec.ts](../web/e2e/design.spec.ts) then tries it at nine sizes.
- Firefox starts from `.tools/browsers/firefox`, a copy of Playwright's folder. Elsewhere Playwright's own is used.
- [Decision 19](decisions/0019-packing-the-page.md) has the rules of the package. `rush site --base /name` writes `dist`, `rush release-check` judges it together with documents, workflows and gate reports. A new kind of file on the page has to be added to `belongs` in [release.mjs](../scripts/release.mjs).
- `rush ci <part>` is what [check.yml](../.github/workflows/check.yml) runs. An action is only used at a full revision, and the guard refuses anything else.
- The source is named by its content everywhere, also in a git checkout, so recordings still fit after a commit. Gate reports name the commit separately.
- `RUSH_TOOLS` lets several checkouts share one toolchain. [fresh.mjs](../scripts/fresh.mjs) uses it to follow the README in a clean copy.
- [Decision 17](decisions/0017-measure-then-change-one-thing.md) has the rules of measuring. `rush gate p16` checks the tools and the published runs. With `CONFIRM_HEAVY=1` it also sends 10,000 buyers. For that the normal stack has to be stopped first (`rush down`), and 6 GB of memory have to be free.
- [BENCHMARKS.md](BENCHMARKS.md) has a part between two markers that `rush bench report` writes from the folders in `evidence/benchmarks/runs`. The rest is written by hand. Those folders are never changed. They name the source they measured, so a later change to the Go code makes them old but not wrong.
- To measure again: `rush bench ladder --heavy`, `rush bench compare --heavy`, `rush bench endpoints --heavy`, then `rush bench report`.
- Never run several test browsers beside a gate. Memory ran out once, and PostgreSQL restarted in the middle of a test.
- The README quotes measured numbers. Every full round records new ones, so compare its table with `evidence` afterwards.
- [Decision 16](decisions/0016-checking-the-checker.md) has the rules of the complete check, the model and the damage. `rush verify complete <run>` is the check, `rush verify every` runs it for many. A new check in `verify` needs a place in `belongs` in [complete.go](../internal/verify/complete.go), or the command refuses to answer.
- A changed rule of the sale also has to be changed in the [model](../internal/model/machine.go). A new one needs a step there and its name in `reached` in [sequence_test.go](../internal/booking/sequence_test.go).
- A sequence that fails is written to [testdata/sequences](../internal/model/testdata/sequences) and stays there. The four files of the broken services change only if the generator changes: `RUSH_UPDATE=1 go test ./internal/model`. More seeds: set `RUSH_SEED` and `RUSH_SEQUENCES`.
- The fault matrix is [scenarios.mjs](../scripts/scenarios.mjs). `rush scenario all` writes `evidence/scenarios`, a single one writes to `.data/scenarios`. A Go test leaves its traces when `RUSH_OBSERVE` names a folder.
- `evidence/verification/corruption.json` is about damaged copies and says so. No damaged file is ever written near the recordings.
- [containers.mjs](../scripts/gates/containers.mjs) runs the Compose stack as project `rush-check` with ports and storage of its own. The page is part of the image, so build it before `up --docker` if it changed.
- Docker Desktop asks on the screen before it shares a folder. Allowed so far: `web/out`, `deploy/prometheus` and two folders in `deploy/grafana`. The first is no longer needed.

- [Decision 9](decisions/0009-fair-waiting-room.md) has the queue rules. `rush line` shows them as text.
- [Decision 10](decisions/0010-frozen-local-audience.md) has the rules of the simulated crowd. `rush audience` sends one.
- The generator is versioned. To change what people do, give it a new name (`audience-2`) and new files, never the same name.
- A new ending for a buyer needs four places: [trace](../internal/trace/audience.go), [verifier](../internal/verify/audience.go), [schema](../contracts/audience.schema.json) and [page](../web/src/lib/crowd.ts).
- [Decision 11](decisions/0011-event-stream.md) has the rules of the event stream, [stream.schema.json](../contracts/stream.schema.json) its messages. The page's reducer is [stream.ts](../web/src/lib/stream.ts), its connection [spectator.ts](../web/src/lib/spectator.ts).
- [Decision 12](decisions/0012-venue-map.md) has the rules of the map. Places come from [pier-09.json](../web/src/lib/pier-09.json) and are pinned by a hash in [venue.test.ts](../web/tests/venue.test.ts). The map takes a `View`, the inspector a `Source`. Both work the same for live and recorded runs.
- A seat's evidence is `GET /v1/runs/{run}/seats/{seat}/history`, and for recordings one file for each row next to the stream ([seat-evidence.schema.json](../contracts/seat-evidence.schema.json)). Every stored answer knows the request it came from and how often it was given out again.
- The `show` recording is made by gate P11. Its log is longer than the 2,000 events a late spectator may catch up on, so the recorder watches from the start.
- [Decision 13](decisions/0013-breaking-it-on-purpose.md) has the rules of the experiments. Their words, inputs and limits are in [drills.json](../contracts/drills.json), what the buyers do in [scripts.go](../internal/drill/scripts.go), what is promised in [promises.go](../internal/drill/promises.go). `rush drill <name>` runs one in the terminal.
- A new experiment needs an entry in drills.json, a script, promises, its name in [drill.schema.json](../contracts/drill.schema.json) and openapi.yaml, and a recording made by gate P12. The page finds it by itself.
- `rush up` starts four programs. The fourth is the harness, which may end only a worker it has started itself. Runs and workers have a crew, "house" or "spare", and a worker only takes payments of its own crew.
- The lab is [lab.ts](../web/src/lib/lab.ts), without any connection to a service. The steps of the race and of the experiments are played by [player.ts](../web/src/lib/player.ts).
- [Decision 14](decisions/0014-inspectable-recordings.md) has the rules of recordings. [cmd/export](../cmd/export/main.go) writes, seals and checks them, [recording.go](../internal/recording/recording.go) has their format, [recording.schema.json](../contracts/recording.schema.json) their index. `rush export <run>` writes one, `rush export check <folder>` needs no database.
- Never edit a file in `evidence/recordings`: its digest is in the index beside it, and the digest of the index is built into the page. Make the recording again, or `export seal` it if only text beside it changed.
- The page knows its recordings from `web/src/generated/catalog.json`, which [copy-recordings.mjs](../web/scripts/copy-recordings.mjs) writes before each build. `RUSH_BASE_PATH` puts the page below a subpath, `RUSH_WITHOUT=audience-show` leaves the largest recording out.
- What an address may say is in [place.ts](../web/src/lib/place.ts). A new word there needs a check, a row in [recording.test.ts](../web/tests/recording.test.ts) and a section that listens with `useArrivals`.
- The tour is [Tour.tsx](../web/src/components/Tour.tsx). Its four stops are named in place.ts, and its numbers come from the recordings.
- [frames.mjs](../scripts/frames.mjs) counts dropped frames while the show is played.
- [Decision 15](decisions/0015-seeing-it-run.md) has the rules of metrics and traces. A new label needs a closed list in [metrics](../internal/metrics/metrics.go), or it becomes `other`. A new route is counted by itself. A new metric is only offered once its series exist from the start, and gate P14 fails if their number changes with buyers.
- The page's operations view is [Operations.tsx](../web/src/components/Operations.tsx), its words and sums are in [operations.ts](../web/src/lib/operations.ts), what the API reads for it in [pulse](../internal/pulse/pulse.go). The recorded one is `evidence/operations/late-payments.json`, made by gate P14.
- A trace is the `X-Request-Id` of a checkout. `#trace=req_…` opens one in the live page.
- Dashboard, alerts and their provisioning are in [deploy](../deploy/grafana/dashboards/rush.json). Gate P14 compares every query with the running programs. `rush up --observe` runs them beside the stack ([observe.mjs](../scripts/observe.mjs)), and the browser test is [dashboards.spec.ts](../web/e2e/dashboards.spec.ts). A new series name in a panel needs a colour there. The runbooks are [projection lag](runbooks/projection-lag.md) and [delayed settlement](runbooks/delayed-settlement.md).
- `rush verify <run> stream` compares what spectators were shown with what was booked. `GET /local/stream` says who is watching and how much is waiting.
- A new kind of event needs [the schema](../contracts/stream.schema.json) and the table of moves in stream.ts.
- Every connection plans its queries anew (`plan_cache_mode` in [store.go](../internal/store/store.go)). Without it a long sale becomes slower and slower.
- Only presets with `eligibility: "queue"` have a line. Collision tests use `"all"`, so no queue hides their races.
- Locks: buyer, ticket, seats, reservation. Payment answers: job, then seat. The queue row is never held while waiting for a seat.
- [crowd.mjs](../scripts/crowd.mjs) holds the load, the Redis kill and the measurement. It edits limits only in disposable databases.
- Redis is optional. Disposable stacks have none unless they ask, `rush up` uses it when it is there, and tests of the cache are skipped without it.
- Tests leave their databases for the test cluster to drop at the end (`RUSH_TEST_SWEEP`), because each drop waits for the disk.

## Limits a reader could trip over

- The seat inspector shows declined payments, cancelled and expired holds where they happened in a crowd. A late approval is shown by the experiment of that name.
- Nobody has tried the page on a real phone, with a real screen reader or in a real Safari. The slowed phone in gate P11 drops many frames.
- The page's button sends 200 buyers. The full house on the page is a recording.
- Without the harness, as in Compose, the worker cannot be killed from the page. The button then plays its recording and says why.
- If the booking service dies in the middle of an experiment, nobody tidies up at once. Holds and payments end by their own deadlines, and the harness ends its worker after a minute.
- An experiment that was stopped has no verdict of success, also if its sale went through.
- The digests of a recording protect against accidents, not against an author who changes everything consistently and builds the page again. They are no signature.
- Digests in the browser need `https` or this computer. Elsewhere the page compares sizes and content, and says so.
- 202 from checkout means "started". Ask `statusUrl` or `orders/mine` for the result.
- A sale is final when the payment is approved. The capture follows, and `verify` says incomplete until it is done.
- A sale whose worker died waits up to 15 seconds for the next one. The P07 gate mostly uses 3 seconds to save time and says so.
- `unresolved` needs a person: `rush reconcile <run>`. Nothing retries it by itself.
- Gate P14 runs Prometheus and Grafana as Windows programs, the container gate runs the images. P14 needs both programs: `rush bootstrap --observe` fetches them, 600 MB.
- The dashboard was looked at in a wide window only, and in Chromium.
- The operations view keeps ten minutes in the memory of one API process. Traces come from the database and stay.
- Compose ran with Docker Desktop on this computer only, not on Linux or macOS. Images are pinned by digest.
- `rush verify every` says `INCOMPLETE` for crowds sent from the page and for those whose journal was overwritten: nobody else knows who never came.
- The model compares two simultaneous requests with both possible orders. It cannot say which one was fair.
- The dispatcher and the cache updates run in the API process. While it is down nobody is called, and grants keep running out.
- A line is fair between tickets, not between people. Two accounts get two tickets.
- The worker writes the spectators' log. Without a worker, seats can be sold, but pages stand still until one is back.
- Lag compares the clocks of programs on one computer. It is not what a visitor far away would see.
- One service process takes 200 spectators. More are told to come back.
- The race, the waiting room and the recovery stories still use recordings or one answer at the end, not the stream.
- `release` (10,000 buyers) and `show` need `--heavy`. More than 10,000 were never tried.
- The page's button runs its crowd inside the API process. `rush audience` uses a process of its own.
- Answer times of the crowd come from one machine that does everything at once. They are not a benchmark. Those are in [BENCHMARKS.md](BENCHMARKS.md).
- A stopped run stays `INCOMPLETE` for good, also after everything it left open has ended.
- `rush gate p08` needs Redis. On Windows that is a community build, because Redis publishes none.
- The overload numbers come from one machine that also runs the clients. They show that the limits hold, not how much a server can take.
- A seat can read HELD or PAYMENT_PENDING for about a second after its deadline. A claim in that second succeeds.
- The sweeper runs inside the API process, one seat at a time. A seat locked by something else can delay it for up to five seconds.
- `rowWaitUs` runs from asking for the seat row to holding it, including one or two round trips. It is not pure lock time.
- Times in the protected run include polling: the worker looks every 100 ms. Do not compare them with the unprotected run.
- Layout and keyboard were checked in Chromium, Firefox and WebKit. Everything else in the browser ran in Chromium only.
- [check.yml](../.github/workflows/check.yml) runs on GitHub since 26 December 2026: Go, page, evidence and the finished site on Linux, all database tests and a small sale on Windows. `publish.yml` has never been started. A gate itself never runs there, only `rush ci`.
- GitHub's computers are slower. The tests of one package take four minutes there and less than two here. A test must not depend on being quick.
- They also stand still now and then, for 7 to 8 seconds in one recorded case. `rush ci database` therefore writes down how long the disk and the timers paused. Only on GitHub, a test that failed because time ran out may pass on its own instead, three times in a row, and the check then carries a warning. Data races, crashes, wrong verdicts and failures without a reason stay red. The rule is `onlyOutOfTime` in [integration.mjs](../scripts/integration.mjs). The gates do not have it.
- Links to other websites in the documents are not looked up by the guard.

## Decisions that differ from the brief

- Scenarios are `POST /local/scenarios` and `POST /local/drills`, not under a run, because each one makes its own run.
- Node replaces `make` as the real entry point. The Makefile wraps it.
- Database passwords and the callback secret are generated into `.env.local`, which is ignored.
- Provider callbacks go to the worker, not the public API.

More in [decisions](decisions), [journal](ENGINEERING_JOURNAL.md), [demo path](DEMO.md).
