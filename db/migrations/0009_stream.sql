-- What spectators see. domain_events stays the truth. A projector copies it into
-- a numbered log and a view of the seats, some milliseconds later. Nothing here
-- is ever read to decide a booking.

-- Events nobody has projected yet. The row is written in the transaction that
-- changes the seat, and taken away by the one that projects it. position is
-- handed out before the commit, so a higher one can become visible first.
-- Working through "everything after the last position" would therefore lose
-- events. The projector takes whatever is here instead.
CREATE TABLE event_outbox (
    position  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    run_id    text NOT NULL,
    event_id  text NOT NULL,
    queued_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX outbox_by_run ON event_outbox (run_id, position);

CREATE FUNCTION queue_event() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO event_outbox (run_id, event_id) VALUES (NEW.run_id, NEW.event_id);
    RETURN NULL;
END $$;
CREATE TRIGGER every_event_is_queued AFTER INSERT ON domain_events
    FOR EACH ROW EXECUTE FUNCTION queue_event();

-- Runs from before this file get their events in the order they happened.
INSERT INTO event_outbox (run_id, event_id)
    SELECT run_id, event_id FROM domain_events ORDER BY occurred_at, run_id, seat_id, seat_version;

-- One row per run. Whoever projects a run holds this row, so there is only ever
-- one writer. The counts are kept up to date event by event, which is why an
-- event that is applied twice would show.
CREATE TABLE projections (
    run_id     text PRIMARY KEY REFERENCES runs,
    cursor     bigint NOT NULL DEFAULT 0 CHECK (cursor >= 0),
    elapsed_ms bigint NOT NULL DEFAULT 0 CHECK (elapsed_ms >= 0),
    held       integer NOT NULL DEFAULT 0 CHECK (held >= 0),
    paying     integer NOT NULL DEFAULT 0 CHECK (paying >= 0),
    sold       integer NOT NULL DEFAULT 0 CHECK (sold >= 0),
    claims     bigint NOT NULL DEFAULT 0, -- how often a seat was taken, ever
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

-- The log spectators read. cursor is 1, 2, 3 without gaps for each run. It is
-- the order of delivery, not proof of what caused what. Each seat's versions
-- are in order. The facts themselves are joined from domain_events.
CREATE TABLE stream_events (
    run_id       text NOT NULL REFERENCES projections,
    cursor       bigint NOT NULL CHECK (cursor > 0),
    event_id     text NOT NULL,
    seat_id      text NOT NULL,
    seat_version bigint NOT NULL,
    elapsed_ms   bigint NOT NULL,      -- for playback, never runs backwards
    visible_at   timestamptz NOT NULL, -- just before the projector's commit
    PRIMARY KEY (run_id, cursor),
    CONSTRAINT event_delivered_once UNIQUE (run_id, event_id),
    CONSTRAINT version_delivered_once UNIQUE (run_id, seat_id, seat_version),
    FOREIGN KEY (run_id, event_id) REFERENCES domain_events
);

-- Seats as of projections.cursor. A seat without a row was never touched. There
-- is no foreign key to seats: checking it would lock rows that buyers need.
CREATE TABLE seat_views (
    run_id         text NOT NULL REFERENCES projections,
    seat_id        text NOT NULL,
    state          text NOT NULL,
    version        bigint NOT NULL,
    reservation_id text, -- null while the seat is free
    buyer_alias    text,
    PRIMARY KEY (run_id, seat_id),
    CONSTRAINT holder_only_when_taken CHECK ((state = 'AVAILABLE') = (reservation_id IS NULL) AND (state = 'AVAILABLE') = (buyer_alias IS NULL))
);

GRANT SELECT, INSERT, DELETE ON event_outbox TO rush_app;
GRANT SELECT, INSERT ON projections, stream_events, seat_views TO rush_app;
GRANT UPDATE (cursor, elapsed_ms, held, paying, sold, claims, updated_at) ON projections TO rush_app;
GRANT UPDATE (state, version, reservation_id, buyer_alias) ON seat_views TO rush_app;
GRANT SELECT ON event_outbox, projections, stream_events, seat_views TO rush_verify;
