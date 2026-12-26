# Projection lag

Seats are booked, but spectators see an old map. Sales are not affected: the
map is a copy, and nobody decides anything by it.

**You see** the line "change not shown" rising on *Oldest work* in Grafana, "Not shown yet" growing under
[Watch it run](http://127.0.0.1:8090/#watch), or the alert `ProjectionLag`
(older than 5 s for 10 s). Normal is well below a second.

A gap in the line is something else: the database does not answer, and the age is unknown.

1. **Is a worker running?** The worker copies the changes. If it is gone, payments wait too,
   so "Payments under way" grows at the same time.
   ```
   node scripts/rush.mjs doctor
   ```
   "Port 8094 free" means that there is none. `node scripts/rush.mjs up` starts everything again.
2. **It runs, and only this grows?** Look for "spectators are not up to date" in `.data/dev/logs/worker.log`.
   It says why. One run that is stuck does not stop the others.
3. **It runs, and everything is slow?** Look at *Waits for rows and connections*. If connections are waited
   for, the database is the narrow place.
4. **Nothing waits, and one page is still old?** Then it is the way to that spectator:
   *How late spectators are*, "readable to sent", and *Slow spectators*. A page that was cut off starts over by itself.

**Do not** delete rows from `event_outbox`. They are the changes nobody has seen yet. A worker that
comes back shows them all, in order and once.

**It is over** when "change not shown" is 0. To be sure that spectators were shown what was booked:

```
node scripts/rush.mjs verify <run> stream
```

Gate P14 does this on purpose: it stops the worker, sells three seats, waits for five seconds of lag, starts it
again and requires the lag to go back to zero and the sales to finish.
