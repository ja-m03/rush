# 15. A fixed number of series, and a trace made of stored rows

**Status:** accepted, P14.

**Question.** Somebody runs this and a payment is late. How do they find out, find the one payment, and see its seat, without a monitoring system being part of the sale?

**Decision.**

- **Metrics have closed labels.** Every label has a list of values, everything else becomes `other`, and every combination exists from the start. The number of series is fixed when a program starts: it cannot grow with buyers, runs, seats, or nonsense in an address. Requests are counted by the pattern of their route, never by their path. [metrics.go](../../internal/metrics/metrics.go) has the lists.
- **Metrics say that something is late, a trace says what.** A trace is named by the number of the buyer's request to pay, `req_…`. The worker takes it from the database with the job, sends it to the provider as a header, and all three write it to their logs.
- **A trace is put together from rows that are stored anyway**: the request, the payment operations, each try, the provider's answers, the seat's changes. New are only the end and the result of a try (migration 0012). So a trace survives the death of every program, and a try whose worker died has no end, which is shown as exactly that.
- **Slow buckets lead to a trace.** The settlement histogram keeps one trace for each bucket as an exemplar. That is not a label and adds no series.
- **The page has its own view and needs nobody for it.** The API keeps ten minutes of samples in memory, one every two seconds, and lists at most 250 payment operations, the worst first. `GET /local/operations` gives both, `GET /local/traces/{trace}` one payment.
- **Late has one meaning:** longer than two seconds, the time the worker waits for one reply. Whatever took longer was not answered the first time.
- **Missing is not zero.** If the database does not answer, its gauges are absent and `rush_reading_ok` is 0. The page says "unknown" and when it last knew.
- **Prometheus and Grafana are an option** (`rush up --observe`, with `--docker` as containers). Both ways read the same files, and the programs on Windows take their settings from compose.yaml. Nothing a sale needs refers to them. Prometheus sits in the network of the programs, because their metrics answer to loopback only, and its port is not published. Grafana is published on loopback, lets visitors look and not change, and asks nobody outside for anything.
- **Dashboard and alerts are files**, with an explanation for each panel. The gate compares every metric, label and value they ask for with what the running programs offer. Then the real Prometheus and Grafana load them, a browser goes from a diamond to the seat, four of the five alerts fire because of a real failure, and the limits of all five are tested with made-up numbers.

**Why not OpenTelemetry?** It would bring a collector and a store to look at one kind of operation, whose steps are already in the database. The names are there if somebody wants to send them on.

**Costs.** About 1,700 series for the three programs, most of them zero. One more update for each try of a payment. The reading asks the database one question every two seconds, over the connections of the event stream and not of the sale.

**Limits.**

- The view is that of one API process. A second one would have its own samples. What comes from the database is the same for both.
- Samples are lost when the API restarts. Traces are not.
- The worker of the experiments has a port of its own choosing, so Prometheus does not read it. Its payments are in the view, which reads the database.
- Exemplars keep the latest payment of each bucket, not the slowest.
- The alert for unresolved payments has fired only with made-up numbers, and `rush gate containers` has run the containers since P15.
- Only the Prometheus data source is switched on in Grafana. The other fourteen would each be a process, about 1 GB together.

**Reconsider when** there is more than one API process, or somebody has to be woken up.
