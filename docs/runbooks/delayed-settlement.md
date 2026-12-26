# Delayed settlement

A payment takes long or is stuck. The buyer sees "payment started" and no result.
The seat is safe: it stays theirs until the payment deadline, and nobody is charged twice, because every
try uses the same key.

**You see** a yellow dot above the line for late ones under [Watch it run](http://127.0.0.1:8090/#watch), a diamond over
2 seconds on *How long payments take* in Grafana, or the alerts `DelayedSettlement` and `UnresolvedPayments`.

## From the chart to the seat

1. **Chart.** Click the highest dot, or the first row of the list below it. In Grafana, click a diamond and follow
   "Where the time went".
2. **Trace.** The bars say where the time went:

   | Bar | Means | Next |
   |---|---|---|
   | *no answer* | The provider said nothing for 2 s | Nothing, if the next try was answered. If all are like this, the provider is down |
   | *had not decided yet* | It has the payment, but no result | Wait. It is asked again, or reports by itself |
   | *Wait for a worker* is long | Nobody was free | *Payments under way*: is "due" growing? Is a worker running? |
   | *never said how it ended* | A worker died or froze. Another took over when its lease ended | Look for a restart in the worker's log |
   | *contradicts*, *refused* | Two answers do not fit together | Do not retry. Somebody has to read both |

3. **Seat.** "Open seat" shows who has it, what was charged and how often the provider was asked.

The trace is the number of the buyer's request (`req_…`). It finds the same payment in all logs:

```
node -e "for (const p of ['api','worker','provider']) for (const l of require('fs').readFileSync('.data/dev/logs/'+p+'.log','utf8').split('\n')) if (l.includes(process.argv[1])) console.log(p, l)" req_…
```

## Payments that need somebody

After twelve tries nobody tries again. Once the cause is gone:

```
node scripts/rush.mjs reconcile <run>
node scripts/rush.mjs verify <run>
```

The first gives them new tries with the same key, the second compares the bookings with the provider's records.
**Do not** change a seat or a job by hand: the money may have moved although nobody was told.

**No dots and no numbers?** If the view says that the database does not answer, nothing is known. That is not the same as nothing
being wrong. Start with `node scripts/rush.mjs doctor`.

Gate P14 walks this way with a payment the provider ignores at first, and compares what it finds with what it had set up.
