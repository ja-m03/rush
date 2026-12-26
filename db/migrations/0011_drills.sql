-- One experiment on the page kills a real payment worker. That must never be the
-- worker everybody else's payments depend on, so a run can name another crew.
-- A crew only takes jobs of its own runs.
ALTER TABLE runs
    DROP CONSTRAINT runs_profile_check,
    ADD CONSTRAINT runs_profile_check CHECK (profile IN ('duel', 'collision', 'payments', 'late-approval', 'waiting-room', 'smoke', 'soak', 'show', 'release', 'worker-restart')),
    ADD COLUMN crew text NOT NULL DEFAULT 'house' CHECK (crew IN ('house', 'spare'));
ALTER TABLE workers
    ADD COLUMN crew text NOT NULL DEFAULT 'house' CHECK (crew IN ('house', 'spare'));
