# Using it

Everything beyond the first two commands of the [README](../README.md).

## Commands

| Command | What it does |
| --- | --- |
| `doctor` | Checks tools, ports, disk and memory, and says what is in the way |
| `demo`, `up`, `down` | Start everything and print the address, start, stop. `down` keeps the data |
| `replay` | The recorded page alone, at http://127.0.0.1:8099 |
| `duel` | Both races as text, and the difference between them |
| `drill <name>`, `line`, `audience`, `recover` | An experiment, the waiting room, a crowd of 200, or real kills of the payment worker, as text |
| `faults`, `scenario F10` | All 24 faults, or one of them, on throwaway storage |
| `verify <run>`, `verify complete <run>`, `verify every` | The separate check of one run, all eight promises for one run, or every run that is not clean |
| `reconcile <run>` | New tries for payments that were given up |
| `export <run>`, `export check <folder>` | Write a run as files, or check such files without a database |
| `corrupt` | Damages copies of real evidence in 23 ways and wants each one noticed |
| `test`, `integration`, `e2e`, `mutate` | Quick tests, tests on a real database, tests in a browser, and sabotaged versions |
| `bench`, `bench report` | A small measurement, or the report from the stored ones. Large ones need `--heavy` |
| `site`, `candidate`, `release-check`, `ci` | Pack the page, build the release candidate, judge what is there, run what GitHub would run |
| `gate p07` | Everything a phase had to show |

Write `node scripts/rush.mjs` in front of each. With `make` they have the same names, except `gate`: `make verify RUN=<id>`, `make scenario NAME=F10`, `make bench PROFILE=release SEED=42 CONFIRM_HEAVY=1`.

With Docker, `node scripts/rush.mjs demo --docker` builds and starts the same programs as containers. The worker cannot be killed from the page there, so that button plays its recording and says why.

## Every seat can explain itself

![The venue in the middle of a sale: 1,000 seats, and the story of seat C-07 beside them](images/room-1440.png)

The map shows all 1,000 seats of the made-up venue Pier 09 at any moment of a sale. Free, held, paying and sold seats differ in shape and not only in color. Choose a seat with the pointer, the keyboard or a searchable list, and the inspector tells who held it, when each deadline was, who was refused, and which order and payment belong to it. "Sold out" appears only if every seat is paid for. [Decision 12](decisions/0012-venue-map.md) explains the map and why it is SVG.

## Break it yourself

![The payment worker is killed: every step, every promise, and the programs that took part](images/drills-1440.png)

Six buttons cause real trouble on your own computer: a hundred buyers at once, eight clicks on Pay, an approval that comes too late, a lost answer, a killed worker, and a spectator who drops out. Each run is a sale of its own, ends by itself, can be stopped, and is judged by a separate check. The published page has no services, so there the same buttons play named recordings. The booking service cannot end any process. A small separate program does that, and only to a worker it has started itself ([decision 13](decisions/0013-breaking-it-on-purpose.md)).

Above them is a model with two buyers and one seat. You decide who goes first. It runs in the browser, says so, and links to the test that asks a real database.

## Check it without trusting it

![The last stop of the tour: the largest recorded sale, its numbers, and how to repeat it](images/tour-4-1440.png)

The page can be published without any service. It then plays recordings of real runs, and **Take the tour** leads through four of them in about a minute. Each recording says where it comes from: run, source, input, time and verdict. "Check it again in this browser" reads all of its files, compares them with their digests, plays every change from the first one and compares the ending with what the database had. If a file was cut off or changed, the page says "Incomplete evidence" and shows no verdict.

The same without a browser and without a database:

```powershell
node scripts/rush.mjs export check evidence/recordings/audience-show
```

The address names the recording, the moment and the seat, so a link like `?run=audience-show&ms=4200&seat=K-12` shows everybody the same picture, also after a reload. The digests protect against accidents. They are no signature: whoever changes everything consistently has made another recording. [Decision 14](decisions/0014-inspectable-recordings.md) has the reasons.

## Find the payment that is late

![Every payment of a crowd as a dot, one of them opened: where its time went, and its seat](images/operations-1440.png)

**Watch it run** draws every payment by how long it took. Click one above the line and see its trace: how long it waited, which try got no answer, when the money moved. Then open its seat. The trace is put together from what the programs store anyway, so it survives their crash. If the database does not answer, the page says "unknown" and never zero.

None of this needs a monitoring system. If you want one, Prometheus and a Grafana dashboard can run beside it. They need another 600 MB, once:

```powershell
node scripts/rush.mjs bootstrap --observe
```

```powershell
node scripts/rush.mjs up --observe
```

The dashboard is then at http://127.0.0.1:3000. A diamond on "How long payments take" is one payment, and its link opens the trace in the page. With `--docker` the same two run as containers.

![The Grafana dashboard with a late payment picked, and the link to where its time went](images/grafana.png)

What to do if [payments are late](runbooks/delayed-settlement.md) or [spectators are behind](runbooks/projection-lag.md) is written down, and [decision 15](decisions/0015-seeing-it-run.md) has the reasons.

## Give the page to somebody else

```powershell
node scripts/rush.mjs site --base /rush
```

This writes the recorded page to `dist/site`, made to live below `/rush`, and checks every file of it. Use the name of your repository for GitHub Pages, or `--base /` for a site of its own. `node dist/serve.mjs --base /rush` shows it on any computer that has Node.

Nothing here publishes by itself. [check.yml](../.github/workflows/check.yml) builds and tests on GitHub and may only read. [publish.yml](../.github/workflows/publish.yml) has to be allowed in the settings and then started by hand. Neither has run on GitHub yet, because this project has no repository there. All of their commands ran on this computer. The reasons are in [decision 19](decisions/0019-packing-the-page.md).
