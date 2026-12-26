-- A waiting room in front of the seats. A run without a queues row is open to
-- all of its buyers. PostgreSQL decides who is next. A cache may only repeat
-- how many people are ahead.
ALTER TABLE runs
    DROP CONSTRAINT runs_profile_check,
    ADD CONSTRAINT runs_profile_check CHECK (profile IN ('duel', 'collision', 'payments', 'late-approval', 'waiting-room'));

-- Whoever changes a run's line locks this row first, so changes to one line
-- happen one after the other, and revision counts them without gaps.
CREATE TABLE queues (
    run_id           text PRIMARY KEY REFERENCES runs,
    slots            integer NOT NULL CHECK (slots BETWEEN 1 AND 1000),
    waiting_limit    integer NOT NULL CHECK (waiting_limit BETWEEN 1 AND 100000),
    grant_ttl_ms     integer NOT NULL CHECK (grant_ttl_ms BETWEEN 500 AND 900000),
    admit_per_second integer NOT NULL CHECK (admit_per_second BETWEEN 1 AND 10000),
    -- ---------------------------------------------------------------------
    last_ticket      bigint NOT NULL DEFAULT 0,
    last_grant       bigint NOT NULL DEFAULT 0,
    waiting          integer NOT NULL DEFAULT 0,
    admitted         integer NOT NULL DEFAULT 0,
    revision         bigint NOT NULL DEFAULT 0,
    closed_at        timestamptz, -- every seat is sold
    CONSTRAINT line_within_limit CHECK (waiting BETWEEN 0 AND waiting_limit),
    CONSTRAINT admitted_within_slots CHECK (admitted BETWEEN 0 AND slots)
);
CREATE INDEX queues_in_use ON queues (run_id) WHERE waiting > 0 OR admitted > 0;

-- One row per ticket. Tickets are numbered 1, 2, 3 in the order in which joining
-- was committed. That order is the whole fairness rule.
CREATE TABLE queue_entries (
    run_id      text NOT NULL REFERENCES queues,
    ticket      bigint NOT NULL CHECK (ticket > 0),
    buyer_id    text NOT NULL,
    join_key    text NOT NULL CHECK (length(join_key) BETWEEN 8 AND 128),
    enqueued_at timestamptz NOT NULL,
    -- ---------------------------------------------------------------------
    state       text NOT NULL DEFAULT 'WAITING'
        CHECK (state IN ('WAITING', 'ADMITTED', 'LEFT', 'LAPSED', 'SERVED', 'SOLD_OUT')),
    closed_at   timestamptz,
    revision    bigint NOT NULL, -- the queue's revision when this row last changed
    PRIMARY KEY (run_id, ticket),
    CONSTRAINT one_ticket_per_join UNIQUE (run_id, buyer_id, join_key),
    UNIQUE (run_id, buyer_id, ticket),
    FOREIGN KEY (run_id, buyer_id) REFERENCES buyers,
    CONSTRAINT ticket_closed_when_ended CHECK ((state IN ('WAITING', 'ADMITTED')) = (closed_at IS NULL))
);
CREATE UNIQUE INDEX one_live_ticket_per_buyer ON queue_entries (run_id, buyer_id) WHERE state IN ('WAITING', 'ADMITTED');
CREATE INDEX tickets_waiting ON queue_entries (run_id, ticket) WHERE state = 'WAITING';
CREATE INDEX tickets_admitted ON queue_entries (run_id, ticket) WHERE state = 'ADMITTED';
CREATE INDEX tickets_by_revision ON queue_entries (run_id, revision);

CREATE FUNCTION refuse_ticket_going_back() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'ticket % cannot go from % to %', OLD.ticket, OLD.state, NEW.state
        USING ERRCODE = 'check_violation', CONSTRAINT = 'tickets_only_move_forward';
END $$;
CREATE TRIGGER tickets_only_move_forward BEFORE UPDATE ON queue_entries
    FOR EACH ROW WHEN (NOT (
        (OLD.state = 'WAITING' AND NEW.state IN ('ADMITTED', 'LEFT', 'SOLD_OUT')) OR
        (OLD.state = 'ADMITTED' AND NEW.state IN ('LEFT', 'LAPSED', 'SERVED', 'SOLD_OUT'))))
    EXECUTE FUNCTION refuse_ticket_going_back();

-- Every permission to shop ever given. Rows are only added, and a ticket can
-- appear once, so a second grant fails and a skipped person stays visible.
CREATE TABLE admission_grants (
    run_id     text NOT NULL,
    grant_no   bigint NOT NULL CHECK (grant_no > 0),
    ticket     bigint NOT NULL,
    buyer_id   text NOT NULL,
    issued_at  timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (run_id, grant_no),
    CONSTRAINT one_grant_per_ticket UNIQUE (run_id, ticket),
    UNIQUE (run_id, buyer_id, ticket),
    FOREIGN KEY (run_id, buyer_id, ticket) REFERENCES queue_entries (run_id, buyer_id, ticket),
    CHECK (expires_at > issued_at)
);
CREATE INDEX grants_by_time ON admission_grants (run_id, issued_at);

-- A claim names the ticket it was made with. In a run with a waiting room the
-- database refuses a claim without a grant that is good at that moment, even
-- if the Go code forgets to ask.
ALTER TABLE reservations
    ADD COLUMN ticket bigint,
    ADD CONSTRAINT claim_names_own_grant FOREIGN KEY (run_id, buyer_id, ticket) REFERENCES admission_grants (run_id, buyer_id, ticket);
CREATE FUNCTION require_admission() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT FROM queues WHERE run_id = NEW.run_id) AND NOT EXISTS (
        SELECT FROM admission_grants g JOIN queue_entries e USING (run_id, ticket)
        WHERE g.run_id = NEW.run_id AND g.ticket = NEW.ticket AND g.buyer_id = NEW.buyer_id AND e.state = 'ADMITTED'
          AND g.issued_at <= NEW.created_at AND NEW.created_at < g.expires_at) THEN
        RAISE EXCEPTION 'buyer % has no admission', NEW.buyer_id
            USING ERRCODE = 'check_violation', CONSTRAINT = 'claim_needs_admission';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER claim_needs_admission BEFORE INSERT ON reservations FOR EACH ROW EXECUTE FUNCTION require_admission();

ALTER TABLE commands
    DROP CONSTRAINT command_answer,
    ADD CONSTRAINT command_answer CHECK (
        (operation = 'hold' AND status IN (201, 403, 404, 409, 410)) OR
        (operation = 'cancel' AND status IN (200, 403, 404, 409, 410)) OR
        (operation = 'checkout' AND status IN (202, 403, 404, 409, 410)));

GRANT SELECT, INSERT ON queues, queue_entries, admission_grants TO rush_app;
GRANT UPDATE (last_ticket, last_grant, waiting, admitted, revision, closed_at) ON queues TO rush_app;
GRANT UPDATE (state, closed_at, revision) ON queue_entries TO rush_app;
GRANT SELECT ON queues, queue_entries, admission_grants TO rush_verify;
