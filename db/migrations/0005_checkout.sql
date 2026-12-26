-- A hold can now become a confirmed order. The buyer pays through a separate
-- provider, so the wait for an answer happens outside any transaction and is
-- remembered here as durable work.

ALTER TABLE runs
    DROP CONSTRAINT runs_profile_check,
    ADD CONSTRAINT runs_profile_check CHECK (profile IN ('duel', 'collision', 'payments', 'late-approval')),
    -- Earlier runs never charged anybody. The defaults only complete their rows.
    ADD COLUMN price_minor bigint NOT NULL DEFAULT 8500 CHECK (price_minor BETWEEN 1 AND 100000000),
    ADD COLUMN currency text NOT NULL DEFAULT 'USD' CHECK (currency ~ '^[A-Z]{3}$'),
    ADD COLUMN payment_ttl_ms integer NOT NULL DEFAULT 60000 CHECK (payment_ttl_ms BETWEEN 1000 AND 900000);

ALTER TABLE seats
    DROP CONSTRAINT seats_state_check,
    ADD CONSTRAINT seats_state_check CHECK (state IN ('AVAILABLE', 'HELD', 'PAYMENT_PENDING', 'CONFIRMED'));

-- The applicable deadline is payment_deadline once checkout has started and
-- expires_at before that.
ALTER TABLE reservations
    ADD COLUMN payment_deadline timestamptz,
    DROP CONSTRAINT reservation_state,
    DROP CONSTRAINT closed_exactly_when_ended,
    DROP CONSTRAINT cancelled_before_deadline,
    DROP CONSTRAINT expired_after_deadline,
    ADD CONSTRAINT reservation_state CHECK (state IN ('HELD', 'PAYMENT_PENDING', 'CONFIRMED', 'CANCELLED', 'EXPIRED', 'DECLINED')),
    ADD CONSTRAINT closed_exactly_when_ended CHECK ((state IN ('HELD', 'PAYMENT_PENDING')) = (closed_at IS NULL)),
    ADD CONSTRAINT cancelled_before_deadline CHECK (state <> 'CANCELLED' OR closed_at < expires_at),
    ADD CONSTRAINT expired_after_deadline CHECK (state <> 'EXPIRED' OR closed_at >= coalesce(payment_deadline, expires_at)),
    ADD CONSTRAINT payment_settled_before_deadline CHECK (state NOT IN ('CONFIRMED', 'DECLINED') OR closed_at < payment_deadline),
    ADD CONSTRAINT payment_needs_checkout CHECK (
        (payment_deadline IS NOT NULL OR state NOT IN ('PAYMENT_PENDING', 'CONFIRMED', 'DECLINED')) AND
        (payment_deadline IS NULL OR state NOT IN ('HELD', 'CANCELLED')));

-- A seat and a buyer stay taken while payment is pending and after it.
DROP INDEX one_active_reservation_per_seat;
DROP INDEX one_active_reservation_per_buyer;
CREATE UNIQUE INDEX one_active_reservation_per_seat ON reservations (run_id, seat_id)
    WHERE state IN ('HELD', 'PAYMENT_PENDING', 'CONFIRMED');
CREATE UNIQUE INDEX one_active_reservation_per_buyer ON reservations (run_id, buyer_id)
    WHERE state IN ('HELD', 'PAYMENT_PENDING', 'CONFIRMED');
CREATE INDEX payments_due ON reservations (payment_deadline) WHERE state = 'PAYMENT_PENDING';

-- Reservations only move forward, and a confirmed one never moves again.
DROP TRIGGER ended_reservation_is_final ON reservations;
DROP FUNCTION refuse_reopening();
CREATE FUNCTION refuse_going_back() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'reservation % cannot go from % to %', OLD.reservation_id, OLD.state, NEW.state
        USING ERRCODE = 'check_violation', CONSTRAINT = 'reservations_only_move_forward';
END $$;
CREATE TRIGGER reservations_only_move_forward BEFORE UPDATE ON reservations
    FOR EACH ROW WHEN (NOT (
        (OLD.state = 'HELD' AND NEW.state IN ('PAYMENT_PENDING', 'CANCELLED', 'EXPIRED')) OR
        (OLD.state = 'PAYMENT_PENDING' AND NEW.state IN ('CONFIRMED', 'DECLINED', 'EXPIRED')
            AND NEW.payment_deadline = OLD.payment_deadline)))
    EXECUTE FUNCTION refuse_going_back();
GRANT UPDATE (payment_deadline) ON reservations TO rush_app;

-- What the buyer agreed to pay, frozen when checkout began. Never changed: the
-- outcome is the reservation's state.
CREATE TABLE checkouts (
    run_id         text NOT NULL,
    checkout_id    text NOT NULL CHECK (checkout_id ~ '^chk_[a-z0-9]{16}$'),
    reservation_id text NOT NULL,
    seat_id        text NOT NULL,
    buyer_id       text NOT NULL,
    amount_minor   bigint NOT NULL CHECK (amount_minor > 0),
    currency       text NOT NULL,
    started_at     timestamptz NOT NULL,
    PRIMARY KEY (run_id, checkout_id),
    CONSTRAINT one_checkout_per_reservation UNIQUE (run_id, reservation_id),
    UNIQUE (run_id, checkout_id, reservation_id, seat_id, buyer_id),
    FOREIGN KEY (run_id, seat_id, reservation_id) REFERENCES reservations (run_id, seat_id, reservation_id),
    FOREIGN KEY (run_id, buyer_id) REFERENCES buyers
);

-- Three separate promises: one order per seat, per buyer and per reservation.
CREATE TABLE orders (
    run_id           text NOT NULL,
    order_id         text NOT NULL CHECK (order_id ~ '^ord_[a-z0-9]{16}$'),
    seat_id          text NOT NULL,
    buyer_id         text NOT NULL,
    reservation_id   text NOT NULL,
    checkout_id      text NOT NULL,
    authorization_id text NOT NULL,
    confirmed_at     timestamptz NOT NULL,
    PRIMARY KEY (run_id, order_id),
    CONSTRAINT one_order_per_seat UNIQUE (run_id, seat_id),
    CONSTRAINT one_order_per_buyer UNIQUE (run_id, buyer_id),
    CONSTRAINT one_order_per_reservation UNIQUE (run_id, reservation_id),
    FOREIGN KEY (run_id, checkout_id, reservation_id, seat_id, buyer_id)
        REFERENCES checkouts (run_id, checkout_id, reservation_id, seat_id, buyer_id)
);

-- Every order number ever issued. It has no rule about seats on purpose: if one
-- were ever sold twice, both numbers must stay visible here.
CREATE TABLE receipt_ledger (
    run_id    text NOT NULL,
    order_id  text NOT NULL,
    seat_id   text NOT NULL,
    buyer_id  text NOT NULL,
    issued_at timestamptz NOT NULL,
    PRIMARY KEY (run_id, order_id)
);

-- One row per payment operation. The key is stored before the first call and
-- used for every retry. The columns above the line never change.
CREATE TABLE jobs (
    run_id           text NOT NULL,
    operation_key    text NOT NULL CHECK (length(operation_key) BETWEEN 8 AND 128),
    kind             text NOT NULL CHECK (kind IN ('authorize', 'capture', 'void')),
    checkout_id      text NOT NULL,
    authorization_id text,
    created_at       timestamptz NOT NULL,
    -- ---------------------------------------------------------------------
    state            text NOT NULL DEFAULT 'OPEN' CHECK (state IN ('OPEN', 'DONE', 'EXHAUSTED')),
    attempts         integer NOT NULL DEFAULT 0,
    attempts_allowed integer NOT NULL DEFAULT 12,
    available_at     timestamptz NOT NULL,
    lease_token      bigint NOT NULL DEFAULT 0, -- goes up with every lease, so an old holder can be told apart
    lease_owner      text,
    lease_expires_at timestamptz,
    finished_at      timestamptz,
    last_error       text,
    PRIMARY KEY (run_id, operation_key),
    CONSTRAINT one_job_per_checkout_and_kind UNIQUE (run_id, checkout_id, kind),
    FOREIGN KEY (run_id, checkout_id) REFERENCES checkouts,
    CONSTRAINT only_authorize_lacks_authorization CHECK ((kind = 'authorize') = (authorization_id IS NULL)),
    CONSTRAINT finished_when_done CHECK ((state = 'OPEN') = (finished_at IS NULL)),
    CONSTRAINT within_budget CHECK (attempts BETWEEN 0 AND attempts_allowed)
);
-- An approval is either captured or voided. Nobody ever plans both.
CREATE UNIQUE INDEX one_ending_per_checkout ON jobs (run_id, checkout_id) WHERE kind IN ('capture', 'void');
CREATE INDEX jobs_open ON jobs (available_at) WHERE state = 'OPEN';

-- The inbox. A reply, a lookup and a callback all say the same kind of thing,
-- so each distinct statement is stored once, together with what it caused.
CREATE TABLE payment_answers (
    run_id           text NOT NULL,
    operation_key    text NOT NULL,
    status           text NOT NULL CHECK (status IN ('pending', 'approved', 'declined', 'captured', 'voided', 'refused')),
    reason           text,
    authorization_id text,
    effect_id        text,
    source           text NOT NULL CHECK (source IN ('reply', 'lookup', 'callback')),
    effect           text NOT NULL CHECK (effect IN ('none', 'order_confirmed', 'seat_released', 'void_queued', 'settled', 'unresolved')),
    received_at      timestamptz NOT NULL,
    PRIMARY KEY (run_id, operation_key, status),
    FOREIGN KEY (run_id, operation_key) REFERENCES jobs
);
CREATE UNIQUE INDEX one_final_answer_per_operation ON payment_answers (run_id, operation_key) WHERE status <> 'pending';

ALTER TABLE commands
    DROP CONSTRAINT command_answer,
    DROP CONSTRAINT success_names_reservation,
    DROP CONSTRAINT seat_known_unless_missing,
    ADD CONSTRAINT command_answer CHECK (
        (operation = 'hold' AND status IN (201, 404, 409)) OR
        (operation = 'cancel' AND status IN (200, 403, 404, 409, 410)) OR
        (operation = 'checkout' AND status IN (202, 403, 404, 409, 410))),
    ADD CONSTRAINT success_names_reservation CHECK ((status IN (200, 201, 202)) = (reservation_id IS NOT NULL)),
    ADD CONSTRAINT seat_known_unless_missing CHECK (seat_id IS NOT NULL OR (operation <> 'hold' AND status = 404));

ALTER TABLE domain_events
    ADD COLUMN operation_key text,
    DROP CONSTRAINT event_transition,
    DROP CONSTRAINT event_has_cause,
    ADD CONSTRAINT event_transition CHECK (
        (kind = 'seat.held' AND from_state = 'AVAILABLE' AND to_state = 'HELD') OR
        (kind IN ('hold.cancelled', 'hold.expired') AND from_state = 'HELD' AND to_state = 'AVAILABLE') OR
        (kind = 'checkout.started' AND from_state = 'HELD' AND to_state = 'PAYMENT_PENDING') OR
        (kind = 'seat.confirmed' AND from_state = 'PAYMENT_PENDING' AND to_state = 'CONFIRMED') OR
        (kind IN ('payment.declined', 'payment.expired') AND from_state = 'PAYMENT_PENDING' AND to_state = 'AVAILABLE')),
    -- A payment answer decides these two. Only time itself needs no cause.
    ADD CONSTRAINT event_has_cause CHECK (CASE
        WHEN kind IN ('seat.confirmed', 'payment.declined') THEN operation_key IS NOT NULL
        WHEN kind IN ('hold.expired', 'payment.expired') THEN true
        ELSE command_id IS NOT NULL END),
    ADD CONSTRAINT event_names_real_operation FOREIGN KEY (run_id, operation_key) REFERENCES jobs;

GRANT SELECT, INSERT ON checkouts, orders, receipt_ledger, jobs, payment_answers TO rush_app;
GRANT UPDATE (state, attempts, attempts_allowed, available_at, lease_token, lease_owner, lease_expires_at, finished_at, last_error) ON jobs TO rush_app;
GRANT SELECT ON checkouts, orders, receipt_ledger, jobs, payment_answers TO rush_verify;
