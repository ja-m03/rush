-- A provider that is up but cannot do its work. Nothing is recorded about the
-- operation itself, only that somebody asked.
ALTER TABLE scenarios
    DROP CONSTRAINT scenarios_name_check,
    ADD CONSTRAINT scenarios_name_check CHECK (name IN
        ('approve', 'decline', 'timeout_first', 'lose_first_reply', 'answer_late', 'shuffled_callbacks', 'capture_outage'));
ALTER TABLE attempts
    DROP CONSTRAINT attempts_handling_check,
    ADD CONSTRAINT attempts_handling_check CHECK (handling IN ('answered', 'dropped_before_processing', 'reply_lost', 'unavailable'));
