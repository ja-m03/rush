-- Generated crowds, see internal/audience.
ALTER TABLE runs
    DROP CONSTRAINT runs_profile_check,
    ADD CONSTRAINT runs_profile_check CHECK (profile IN ('duel', 'collision', 'payments', 'late-approval', 'waiting-room', 'smoke', 'soak', 'show', 'release'));
