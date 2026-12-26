-- The protected claim. Every uniqueness promise below holds even if the Go
-- code forgets its own check.

CREATE TABLE buyers (
    run_id         text NOT NULL REFERENCES runs,
    buyer_id       text NOT NULL CHECK (buyer_id ~ '^[a-z0-9-]{1,32}$'),
    alias          text NOT NULL,
    name           text NOT NULL,
    session_sha256 text NOT NULL UNIQUE CHECK (session_sha256 ~ '^[0-9a-f]{64}$'),
    PRIMARY KEY (run_id, buyer_id)
);

CREATE TABLE seats (
    run_id                text NOT NULL REFERENCES runs,
    seat_id               text NOT NULL CHECK (seat_id ~ '^[A-Y]-(0[1-9]|[1-3][0-9]|40)$'),
    state                 text NOT NULL DEFAULT 'AVAILABLE' CHECK (state IN ('AVAILABLE', 'HELD')),
    version               bigint NOT NULL DEFAULT 0 CHECK (version >= 0),
    active_reservation_id text,
    PRIMARY KEY (run_id, seat_id),
    -- A seat is held exactly when it names the reservation holding it.
    CONSTRAINT seat_state_matches_holder CHECK ((state = 'AVAILABLE') = (active_reservation_id IS NULL))
);

CREATE TABLE reservations (
    run_id         text NOT NULL,
    reservation_id text NOT NULL CHECK (reservation_id ~ '^hold_[a-z0-9]{16}$'),
    seat_id        text NOT NULL,
    buyer_id       text NOT NULL,
    state          text NOT NULL CHECK (state IN ('HELD')),
    created_at     timestamptz NOT NULL,
    expires_at     timestamptz NOT NULL,
    PRIMARY KEY (run_id, reservation_id),
    UNIQUE (run_id, seat_id, reservation_id),
    FOREIGN KEY (run_id, seat_id) REFERENCES seats,
    FOREIGN KEY (run_id, buyer_id) REFERENCES buyers,
    CHECK (expires_at > created_at)
);

-- The two rules that decide the race, independent of any application check.
CREATE UNIQUE INDEX one_active_reservation_per_seat ON reservations (run_id, seat_id) WHERE state = 'HELD';
CREATE UNIQUE INDEX one_active_reservation_per_buyer ON reservations (run_id, buyer_id) WHERE state = 'HELD';
CREATE INDEX reservations_due ON reservations (expires_at) WHERE state = 'HELD';

-- Naming seat and reservation together means a seat can only point at a
-- reservation for that same seat in that same run.
ALTER TABLE seats ADD CONSTRAINT seat_holder_is_for_this_seat
    FOREIGN KEY (run_id, seat_id, active_reservation_id) REFERENCES reservations (run_id, seat_id, reservation_id);

-- One row per settled command. There is no "processing" state: the row and the
-- booking change it describes commit together or not at all.
CREATE TABLE commands (
    run_id          text NOT NULL,
    buyer_id        text NOT NULL,
    operation       text NOT NULL CHECK (operation IN ('hold')),
    idempotency_key text NOT NULL CHECK (length(idempotency_key) BETWEEN 8 AND 128),
    command_id      text NOT NULL UNIQUE CHECK (command_id ~ '^cmd_[a-z0-9]{16}$'),
    fingerprint     text NOT NULL CHECK (fingerprint ~ '^[0-9a-f]{64}$'),
    status          integer NOT NULL CHECK (status IN (201, 404, 409)),
    response        jsonb NOT NULL,
    seat_id         text NOT NULL,
    reservation_id  text,
    arrived_at      timestamptz NOT NULL, -- just before asking for the seat row
    decided_at      timestamptz NOT NULL, -- database clock, read after the row was locked
    backend_pid     integer NOT NULL,
    PRIMARY KEY (run_id, buyer_id, operation, idempotency_key),
    UNIQUE (run_id, command_id),
    FOREIGN KEY (run_id, buyer_id) REFERENCES buyers,
    FOREIGN KEY (run_id, reservation_id) REFERENCES reservations,
    CHECK ((status = 201) = (reservation_id IS NOT NULL)),
    CHECK (decided_at >= arrived_at)
);
-- A reservation is created by one command, not reissued by another.
CREATE UNIQUE INDEX one_command_per_reservation ON commands (run_id, reservation_id) WHERE reservation_id IS NOT NULL;
CREATE INDEX commands_by_seat ON commands (run_id, seat_id, decided_at);

-- Immutable history, written in the same transaction as the change.
CREATE TABLE domain_events (
    run_id         text NOT NULL,
    event_id       text NOT NULL CHECK (event_id ~ '^evt_[a-z0-9]{16}$'),
    seat_id        text NOT NULL,
    seat_version   bigint NOT NULL CHECK (seat_version > 0),
    kind           text NOT NULL CHECK (kind IN ('seat.held')),
    from_state     text NOT NULL,
    to_state       text NOT NULL,
    buyer_id       text NOT NULL,
    reservation_id text NOT NULL,
    command_id     text NOT NULL,
    occurred_at    timestamptz NOT NULL,
    PRIMARY KEY (run_id, event_id),
    UNIQUE (run_id, seat_id, seat_version),
    FOREIGN KEY (run_id, seat_id, reservation_id) REFERENCES reservations (run_id, seat_id, reservation_id),
    FOREIGN KEY (run_id, command_id) REFERENCES commands (run_id, command_id) DEFERRABLE INITIALLY DEFERRED
);

GRANT SELECT, INSERT ON buyers, seats, reservations, commands, domain_events TO rush_app;
GRANT UPDATE (state, version, active_reservation_id) ON seats TO rush_app;
GRANT SELECT ON seats, reservations, commands, domain_events TO rush_verify;
GRANT SELECT (run_id, buyer_id, alias, name) ON buyers TO rush_verify; -- not the session digest
