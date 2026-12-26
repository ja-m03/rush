-- What an inspector of one seat wants to follow: which request made a command,
-- and which later requests were answered with what that command had stored.
ALTER TABLE commands ADD COLUMN request_id text; -- unknown for commands from before this file

-- A repeat changes nothing about the sale, so it is not a domain event. It is
-- written down because "asked twice, booked once" can only be shown with it.
CREATE TABLE command_replays (
    run_id      text NOT NULL,
    command_id  text NOT NULL,
    request_id  text,
    replayed_at timestamptz NOT NULL,
    FOREIGN KEY (run_id, command_id) REFERENCES commands (run_id, command_id)
);
CREATE INDEX replays_by_command ON command_replays (run_id, command_id);

GRANT SELECT, INSERT ON command_replays TO rush_app;
GRANT SELECT ON command_replays TO rush_verify;
