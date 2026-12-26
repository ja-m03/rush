# 4. Place database decisions on the clients' timeline by bounding the offset

**Context.** The trace mixes client times and PostgreSQL's decision times. On Windows, Go's clock can advance in steps of up to 15.6 ms, longer than the whole race.

**Decision.** Clients read the performance counter (`internal/mono`). Each decision must fall between sending that request and receiving its reply, so every reply bounds the clock offset from both sides. The intersection's midpoint is used, and its half-width is stored as `clockErrorUs` and shown in the evidence.

**Cost.** Database steps are derived, not observed directly by the clients. Order between a client step and a database step closer than the stated error is not proven. The winner never depends on this: it comes from the stored rows.

**Reconsider when** clients and database run on different machines.
