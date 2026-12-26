-- What the clients recorded and what the separate check concluded about it.
CREATE TABLE run_reports (
    run_id     text PRIMARY KEY REFERENCES runs,
    trace      jsonb NOT NULL,
    report     jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
GRANT SELECT, INSERT ON run_reports TO rush_app;
GRANT SELECT ON run_reports TO rush_verify;
