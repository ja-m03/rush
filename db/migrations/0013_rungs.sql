-- Two more crowds, for measuring what a larger one does to the service.
ALTER TABLE runs
    DROP CONSTRAINT runs_profile_check,
    ADD CONSTRAINT runs_profile_check CHECK (profile IN ('duel', 'collision', 'payments', 'late-approval', 'waiting-room', 'smoke', 'soak', 'show', 'rung-2500', 'rung-5000', 'release', 'worker-restart'));
