-- Who worked on a payment, and when. A worker can die at any moment, so this is
-- written when a job is taken, not when it is finished. Rows are only added.
CREATE TABLE workers (
    worker_id  text PRIMARY KEY,
    pid        integer NOT NULL,
    started_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE job_attempts (
    run_id           text NOT NULL,
    operation_key    text NOT NULL,
    attempt          integer NOT NULL CHECK (attempt > 0),
    lease_token      bigint NOT NULL,
    worker_id        text NOT NULL,
    leased_at        timestamptz NOT NULL,
    lease_expires_at timestamptz NOT NULL,
    PRIMARY KEY (run_id, operation_key, attempt),
    CONSTRAINT one_attempt_per_lease UNIQUE (run_id, operation_key, lease_token),
    FOREIGN KEY (run_id, operation_key) REFERENCES jobs,
    CHECK (lease_expires_at > leased_at)
);

-- Attempts made before this log existed cannot be made up afterwards. They are
-- counted, so that a gap in the log still shows.
ALTER TABLE jobs ADD COLUMN attempts_before_log integer NOT NULL DEFAULT 0;
UPDATE jobs SET attempts_before_log = attempts;

-- The lease under which an answer was stored. A callback has none.
ALTER TABLE payment_answers
    ADD COLUMN lease_token bigint,
    ADD CONSTRAINT callbacks_hold_no_lease CHECK (source <> 'callback' OR lease_token IS NULL);

GRANT SELECT, INSERT ON workers, job_attempts TO rush_app;
GRANT SELECT ON workers, job_attempts TO rush_verify;
