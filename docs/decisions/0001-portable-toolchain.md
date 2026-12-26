# 1. Portable toolchain first, Compose beside it

**Context.** The brief prefers a container-first path on Windows. The machine had no Docker, Go or PostgreSQL, and 26 GB of free disk. The owner chose portable downloads over installing Docker Desktop.

**Decision.** `scripts/bootstrap.mjs` unpacks pinned Go, PostgreSQL, GCC and, since P08, Redis into `.tools`, checking SHA-256. Node runs the commands because `make` is absent on Windows. `compose.yaml` offers the same stack with images pinned by digest.

**Cost.** Two ways to start mean two ways to break. The Compose path was written in P00 and first ran in P15, where four things were wrong. `rush gate containers` now checks it. PostgreSQL's publisher lists no checksum, so that pin comes from the first download and detects later change only.

**Reconsider when** Docker is available, or CI on Linux makes containers the common case.
