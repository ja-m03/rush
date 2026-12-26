-- A run is one isolated experiment. Every later table carries run_id in its
-- keys, so nothing can cross from one run into another.
CREATE TABLE runs (
    run_id          text PRIMARY KEY CHECK (run_id ~ '^run_[a-z0-9]{16}$'),
    profile         text NOT NULL CHECK (profile IN ('duel', 'collision')),
    venue           text NOT NULL,
    seed            bigint NOT NULL,
    manifest_sha256 text NOT NULL CHECK (manifest_sha256 ~ '^[0-9a-f]{64}$'),
    revision        text NOT NULL,
    hold_ttl_ms     integer NOT NULL CHECK (hold_ttl_ms BETWEEN 1000 AND 900000),
    created_at      timestamptz NOT NULL DEFAULT clock_timestamp()
);

GRANT USAGE ON SCHEMA public TO rush_app, rush_verify;
GRANT SELECT, INSERT ON runs TO rush_app;
GRANT SELECT ON runs TO rush_verify;
GRANT SELECT ON schema_migrations TO rush_app, rush_verify;
