# Release candidate 1

The candidate is a folder on the computer where it was made. The source is public on [GitHub](https://github.com/ja-m03/rush) since 28 December 2026, by the owner's decision. The recorded page is not published, and there is no license yet.

| | |
| --- | --- |
| Folder | `dist/rush-rc1`, made by `node scripts/rush.mjs candidate` |
| The page alone | `node page/serve.mjs` in that folder, then http://127.0.0.1:8099 |
| Everything | in its folder `source`: `node scripts/rush.mjs bootstrap`, then `node scripts/rush.mjs demo`, then http://127.0.0.1:8090 |
| What is in it | `source` is what a clone would contain, `page` the finished page, `SHA256SUMS` a digest of every file, `CANDIDATE.json` the source and what was checked |

## Checklist

Each line is checked by [gate P19](../evidence/gates/p19.json) or by the gate it names, for the source that the report names.

- [x] All earlier gates passed for this source, also in containers
- [x] Every link in the documents leads somewhere, and every link to a line of code still finds the name it promises
- [x] Every number quoted in the README, the evidence table and the incident report is the one in its file
- [x] The page has only measured recordings of this source, no secret, and never asks this computer ([gate P18](../evidence/gates/p18.json))
- [x] The demonstration works as it is written, and fits into 60 seconds and five minutes ([rehearsal](../evidence/rehearsal.json))
- [x] Each change in the study sheet makes the test fail that it names
- [x] A clean copy of the candidate works by its README alone, with the toolchain already fetched
- [ ] The owner has read it, tried the demonstration aloud, and answered question 11 of the [study sheet](STUDY.md)
- [ ] Somebody else has followed the README on another computer
- [x] The checks have run on [GitHub](https://github.com/ja-m03/rush/actions/workflows/check.yml), on computers that had never seen the project
- [x] The owner has decided to make the repository public
- [ ] The owner has decided whether to publish the recorded page too. Then: `RUSH_PUBLISH` set to `yes`, and `publish.yml` started by hand ([decision 19](decisions/0019-packing-the-page.md))

## What is verified, failed, untested and optional

**Verified** by running it on this computer: both races, expiry, payment, recovery after real kills, the line, the crowd, the live stream, the map, the experiments, recordings, metrics, the checker and its own checks, the design at nine sizes in three engines, the packed page, Docker Compose. The reports are in [evidence/gates](../evidence/gates).

**Failed**, and left as it is:

- One of the predictions: joining the line did not become faster in a whole crowd ([BENCHMARKS.md](BENCHMARKS.md)).
- On a simulated slow phone, a recorded sale of 1,000 seats does not run smoothly ([gate P11](../evidence/gates/p11.json)).

No check of correctness fails.

**Untested:** a real phone, a real screen reader, a real Safari, macOS, the services with a database on Linux outside containers, publishing, more than 10,000 buyers, the loss of a disk. The full list is in [LIMITS.md](LIMITS.md).

**Optional.** Nothing below is needed for a sale: Redis, Prometheus and Grafana, Docker, k6. None of the three larger extensions from the plan (seats side by side, a finder of counterexamples, a study of fairness) was started. A small part of the second exists: the model makes a failing sequence as short as possible.

## Points

By the list of the project's plan. The author of the code gave these points, so read the last column first.

| Area | Points | Shown by | Missing |
| --- | --- | --- | --- |
| Correctness | 25 of 25 | Real connections that collide ([P02](../evidence/gates/p02.json)), deadlines under a lock ([P04](../evidence/gates/p04.json)), uniqueness in the database, receipts compared by three programs ([matrix](../evidence/scenarios/matrix.json)) | |
| Recovery | 15 of 15 | Kills at four named moments, traces across the restart, the same payment, the same order ([P07](../evidence/gates/p07.json)) | Losing the disk is outside of it |
| Product clarity | 13 of 15 | First action visible at every size, the same story by keyboard ([review](DESIGN_REVIEW.md)) | No real phone, nobody else has tried it |
| Measurement | 14 of 15 | Frozen input, nothing dropped, three runs each, raw files, one change with a prediction ([BENCHMARKS.md](BENCHMARKS.md)) | The generator shares the computer with what it measures |
| Replay | 10 of 10 | The same ending wherever one jumps to, recorded and live are labeled, works without any service ([P13](../evidence/gates/p13.json)) | |
| Maintainability | 9 of 10 | A clean copy works by its README ([P18](../evidence/gates/p18.json)), the checks run on GitHub, limits and commands are written down | Nobody else has worked on it |
| Communication | 7 of 10 | Demonstration, diagram, incident report | What the owner contributed can only be said by the owner |

Together 93 of 100. A sum hides more than it shows: one seat sold twice in the protected version would make it worthless.

None of the reasons to reject a release applies: no invented result, no protected seat sold twice, no hidden loss of traffic, no open payment shown as clean, no fault control reachable from outside, nothing private, a first action that works, and no recording that calls itself live.
