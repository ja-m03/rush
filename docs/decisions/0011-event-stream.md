# 11. A numbered log beside the sale, and spectators who can fall behind

**Status:** accepted, P10.

**Question.** How do pages see every change of every seat at once, without a gap, without counting anything twice, and without a buyer ever waiting for somebody who only watches?

**Decision.**

- **Three steps, three times.** A booking writes its event in its own transaction (`decidedAt`). A projector copies it into a numbered log, where spectators can read it (`visibleAt`). The service sends it, and the page notes when it arrived. The lag between any two of them can be measured, and the page shows it.
- **An outbox, not a bookmark.** The number of an event is handed out before its transaction commits, so event 8 can become visible before event 7. A reader that remembers "I have seen everything up to 8" loses 7 for good. A database trigger therefore puts every event into `event_outbox`, and the projector works through whatever is there and takes it away in the same transaction that writes the log. The log's own numbers, 1, 2, 3 for each run, have no gaps.
- **One writer for each run.** Whoever holds the run's row in `projections` writes. A second projector finds the row taken and moves on. Everything it knows is in the database, so killing it at any moment neither loses an event nor applies one twice.
- **In order for each seat.** Versions of a seat go up by one. A change whose predecessor is missing waits for it, while other seats go on. Between seats, the log's order is the order of delivery and not proof of what caused what.
- **The worker projects, the service sends.** They share only the database. Without a worker, seats are still sold and pages stand still.
- **Reading once for everybody.** The service reads each watched run's log once every 25 ms, encodes it once, and puts it into a queue for each spectator. A queue holds 64 messages. If it is full, that spectator is let go and told to start over. Nobody waits for them, and sending holds no database connection. Who has read further than the room when they join gets only the rest of its next message.
- **Pages count for themselves.** A page reads a snapshot and then applies events after the snapshot's cursor. It skips what it has, stops at a gap and connects again with its own cursor. A resync message, damaged data, or three attempts without a line lead to a new snapshot. When nothing has happened for two seconds, it compares its seats with the service's own list by hash.
- **One reducer.** The live page and the recorded one use the same function. The verifier, the gate and the service each have their own version of the hash, so a mistake in one shows.

**Limits per process.** 200 spectators, 64 messages each, 2,000 events of catching up, five seconds to accept one message, a sign of life every two seconds. The page gives up on a silent line after five seconds and tries again after 0.25 to 5 seconds.

**Alternatives.** `NOTIFY` would save the 25 ms between looks, but every booking that uses it queues for one lock at commit. Reading PostgreSQL's replication log avoids the outbox, but needs a server setting and a slot that fills the disk when nobody reads it. Redis Streams or Kafka would be a second place that can disagree with the first. Server-Sent Events would have been enough for data that flows one way, and simpler. WebSocket was asked for by the brief, and it gives a clear reason when a connection ends.

**Cost.** One extra row for each change, written and deleted. About 25 ms of delay by design, on each side. Two tables that repeat what the events already say.

**PostgreSQL has to plan with today's numbers.** A sale fills tables that were empty a moment before. PostgreSQL kept the plan it had made for the empty ones and read the whole run for every new row, also in foreign key checks. After ten seconds of heavy booking, spectators were almost eight seconds behind. All connections now ask for a new plan each time (`plan_cache_mode`). The projector then stayed within about 20 ms, and bookings no longer became slower as a sale grew.

**Limits.** The crowd's progress uses a second connection that sends only the newest state. It is not a log and has no gaps to detect. Lag compares clocks of one computer. Across computers it would include the difference between their clocks. A run with more events than the outbox can pass on has not been measured before P16.

**Reconsider when** one service process is not enough for the spectators, or the 25 ms matter.
