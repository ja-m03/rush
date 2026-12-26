-- Holds can now end. A reservation closes once, for a stated reason, on the
-- right side of its deadline, and never comes back.
ALTER TABLE reservations
    DROP CONSTRAINT reservations_state_check,
    ADD COLUMN closed_at timestamptz,
    ADD CONSTRAINT reservation_state CHECK (state IN ('HELD', 'CANCELLED', 'EXPIRED')),
    ADD CONSTRAINT closed_exactly_when_ended CHECK ((state = 'HELD') = (closed_at IS NULL)),
    -- At the exact deadline expiry wins: cancelling needs strictly less.
    ADD CONSTRAINT cancelled_before_deadline CHECK (state <> 'CANCELLED' OR closed_at < expires_at),
    ADD CONSTRAINT expired_after_deadline CHECK (state <> 'EXPIRED' OR closed_at >= expires_at);

CREATE FUNCTION refuse_reopening() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'reservation % already ended', OLD.reservation_id
        USING ERRCODE = 'check_violation', CONSTRAINT = 'ended_reservation_is_final';
END $$;
CREATE TRIGGER ended_reservation_is_final BEFORE UPDATE ON reservations
    FOR EACH ROW WHEN (OLD.state <> 'HELD') EXECUTE FUNCTION refuse_reopening();

GRANT UPDATE (state, closed_at) ON reservations TO rush_app;

ALTER TABLE commands
    DROP CONSTRAINT commands_operation_check,
    DROP CONSTRAINT commands_status_check,
    DROP CONSTRAINT commands_check, -- (status = 201) = (reservation_id IS NOT NULL)
    ALTER COLUMN seat_id DROP NOT NULL,
    ADD CONSTRAINT command_answer CHECK (
        (operation = 'hold' AND status IN (201, 404, 409)) OR
        (operation = 'cancel' AND status IN (200, 403, 404, 409, 410))),
    ADD CONSTRAINT success_names_reservation CHECK ((status IN (200, 201)) = (reservation_id IS NOT NULL)),
    ADD CONSTRAINT seat_known_unless_missing CHECK (seat_id IS NOT NULL OR (operation = 'cancel' AND status = 404));

-- One command may create a reservation and one may cancel it.
DROP INDEX one_command_per_reservation;
CREATE UNIQUE INDEX one_success_per_reservation_and_operation
    ON commands (run_id, reservation_id, operation) WHERE reservation_id IS NOT NULL;

ALTER TABLE domain_events
    DROP CONSTRAINT domain_events_kind_check,
    ALTER COLUMN command_id DROP NOT NULL,
    ADD CONSTRAINT event_transition CHECK (
        (kind = 'seat.held' AND from_state = 'AVAILABLE' AND to_state = 'HELD') OR
        (kind IN ('hold.cancelled', 'hold.expired') AND from_state = 'HELD' AND to_state = 'AVAILABLE')),
    -- Only the sweeper acts without a buyer's command behind it.
    ADD CONSTRAINT event_has_cause CHECK (command_id IS NOT NULL OR kind = 'hold.expired'),
    -- A reservation takes its seat once and gives it back once.
    ADD CONSTRAINT one_event_per_reservation_and_state UNIQUE (run_id, reservation_id, to_state);
