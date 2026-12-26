-- The schema of a booking system that trusts its own reads. It lives in a
-- separate database. Nothing here stops two orders for one seat. That is the
-- point of the experiment, so do not copy it.
CREATE TABLE seats (
    run_id          text NOT NULL,
    seat_id         text NOT NULL,
    state           text NOT NULL CHECK (state IN ('AVAILABLE', 'CONFIRMED')),
    holder_buyer_id text,
    order_id        text,
    version         bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (run_id, seat_id)
);

-- Append-only, so a second issuance cannot vanish behind the last seat update.
CREATE TABLE receipt_ledger (
    run_id    text NOT NULL,
    order_id  text NOT NULL,
    seat_id   text NOT NULL,
    buyer_id  text NOT NULL,
    issued_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (run_id, order_id),
    FOREIGN KEY (run_id, seat_id) REFERENCES seats
);

-- What each buyer saw and was told, kept apart from what the seat row says.
CREATE TABLE buyer_replies (
    run_id      text NOT NULL,
    buyer_id    text NOT NULL,
    status      text NOT NULL CHECK (status IN ('confirmed', 'unavailable')),
    order_id    text,
    read_state  text NOT NULL,
    backend_pid integer NOT NULL,
    sent_us     bigint NOT NULL,
    read_us     bigint NOT NULL,
    replied_us  bigint NOT NULL,
    PRIMARY KEY (run_id, buyer_id)
);

GRANT USAGE ON SCHEMA public TO rush_verify;
GRANT SELECT ON seats, receipt_ledger, buyer_replies, schema_migrations TO rush_verify;
