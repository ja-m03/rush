-- Taking a slow payment apart. The first attempt log says when a worker took a
-- job up. This adds when and how it ended, so the time in between can be told
-- from the time spent waiting for the next try.
ALTER TABLE job_attempts
    ADD COLUMN ended_at timestamptz, -- null while under way, and for good if the worker died
    ADD COLUMN result text CHECK (result IN ('settled', 'pending', 'no_answer', 'rejected', 'contradiction', 'failed')),
    ADD CONSTRAINT ended_with_a_result CHECK ((ended_at IS NULL) = (result IS NULL));
GRANT UPDATE (ended_at, result) ON job_attempts TO rush_app;

-- A trace is named by the request that started the checkout.
CREATE INDEX checkouts_by_request ON commands (request_id) WHERE operation = 'checkout' AND reservation_id IS NOT NULL;

-- What the operations view asks every few seconds must not read every sale there ever was.
CREATE INDEX jobs_recent ON jobs (created_at);
CREATE INDEX jobs_exhausted ON jobs (finished_at) WHERE state = 'EXHAUSTED';
CREATE INDEX answers_refused ON payment_answers (received_at) WHERE status = 'refused';
