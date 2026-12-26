-- The provider also announces its answers. Announcements repeat and can arrive
-- in the wrong order, so the receiver has to cope with both.
ALTER TABLE scenarios
    DROP CONSTRAINT scenarios_name_check,
    ADD CONSTRAINT scenarios_name_check CHECK (name IN
        ('approve', 'decline', 'timeout_first', 'lose_first_reply', 'answer_late', 'shuffled_callbacks'));

-- What to announce and when, written together with the answer itself.
CREATE TABLE callbacks (
    run_id        text NOT NULL,
    operation_key text NOT NULL,
    says          text NOT NULL CHECK (says IN ('pending', 'final')),
    copy          integer NOT NULL CHECK (copy > 0),
    due_at        timestamptz NOT NULL,
    PRIMARY KEY (run_id, operation_key, says, copy),
    FOREIGN KEY (run_id, operation_key) REFERENCES operations
);
CREATE INDEX callbacks_due ON callbacks (due_at);

-- Every try at delivering one.
CREATE TABLE deliveries (
    run_id        text NOT NULL,
    operation_key text NOT NULL,
    says          text NOT NULL,
    copy          integer NOT NULL,
    try           integer NOT NULL CHECK (try > 0),
    outcome       text NOT NULL CHECK (outcome IN ('acknowledged', 'refused', 'no_reply')),
    sent_at       timestamptz NOT NULL,
    PRIMARY KEY (run_id, operation_key, says, copy, try),
    FOREIGN KEY (run_id, operation_key, says, copy) REFERENCES callbacks
);
GRANT SELECT, INSERT ON callbacks, deliveries TO rush_provider;
GRANT SELECT ON callbacks, deliveries TO rush_verify;
