-- The provider's own memory, in its own database. Its role may only read and
-- add rows. No answer is ever edited, so none can be contradicted later.

-- How the provider treats one synthetic buyer. Chosen once, before that buyer
-- pays, and never changed.
CREATE TABLE scenarios (
    run_id     text NOT NULL CHECK (run_id ~ '^run_[a-z0-9]{16}$'),
    buyer_id   text NOT NULL CHECK (buyer_id ~ '^[a-z0-9-]{1,32}$'),
    name       text NOT NULL CHECK (name IN ('approve', 'decline', 'timeout_first', 'lose_first_reply', 'answer_late')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (run_id, buyer_id)
);

-- One row per settled operation. The caller chooses the key and reuses it for
-- every retry of the same intent.
CREATE TABLE operations (
    run_id           text NOT NULL CHECK (run_id ~ '^run_[a-z0-9]{16}$'),
    operation_key    text NOT NULL CHECK (length(operation_key) BETWEEN 8 AND 128),
    kind             text NOT NULL CHECK (kind IN ('authorize', 'capture', 'void')),
    fingerprint      text NOT NULL CHECK (fingerprint ~ '^[0-9a-f]{64}$'),
    payment_id       text NOT NULL,
    buyer_id         text NOT NULL,
    amount_minor     bigint NOT NULL CHECK (amount_minor BETWEEN 1 AND 100000000),
    currency         text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    outcome          text NOT NULL,
    reason           text,
    authorization_id text,
    accepted_at      timestamptz NOT NULL,
    available_at     timestamptz NOT NULL, -- until then the answer is "pending"
    PRIMARY KEY (run_id, operation_key),
    UNIQUE (run_id, operation_key, kind),
    CONSTRAINT outcome_fits_kind CHECK (
        (kind = 'authorize' AND outcome IN ('approved', 'declined')) OR
        (kind = 'capture' AND outcome IN ('captured', 'refused')) OR
        (kind = 'void' AND outcome IN ('voided', 'refused'))),
    CONSTRAINT refusals_say_why CHECK ((reason IS NOT NULL) = (outcome IN ('declined', 'refused'))),
    CONSTRAINT only_declines_lack_authorization CHECK ((authorization_id IS NULL) = (outcome = 'declined')),
    CHECK (available_at >= accepted_at)
);
-- A caller that loses its key cannot charge the same payment twice.
CREATE UNIQUE INDEX one_authorize_per_payment ON operations (run_id, payment_id) WHERE kind = 'authorize';

-- The effects. Operations record what was said, these record what was done.
CREATE TABLE authorizations (
    run_id           text NOT NULL,
    authorization_id text NOT NULL CHECK (authorization_id ~ '^auth_[a-z0-9]{16}$'),
    operation_key    text NOT NULL,
    created_at       timestamptz NOT NULL,
    PRIMARY KEY (run_id, authorization_id),
    CONSTRAINT one_authorization_per_operation UNIQUE (run_id, operation_key),
    FOREIGN KEY (run_id, operation_key) REFERENCES operations
);
CREATE TABLE settlements (
    run_id           text NOT NULL,
    effect_id        text NOT NULL CHECK (effect_id ~ '^eff_[a-z0-9]{16}$'),
    authorization_id text NOT NULL,
    kind             text NOT NULL CHECK (kind IN ('capture', 'void')),
    operation_key    text NOT NULL,
    created_at       timestamptz NOT NULL,
    PRIMARY KEY (run_id, effect_id),
    CONSTRAINT one_settlement_per_operation UNIQUE (run_id, operation_key),
    -- Captured or voided, never both and never twice.
    CONSTRAINT one_ending_per_authorization UNIQUE (run_id, authorization_id),
    FOREIGN KEY (run_id, authorization_id) REFERENCES authorizations,
    FOREIGN KEY (run_id, operation_key, kind) REFERENCES operations (run_id, operation_key, kind)
);

-- Every request that reached the provider, including those it was told to
-- ignore. Attempts and effects are counted separately on purpose.
CREATE TABLE attempts (
    run_id        text NOT NULL,
    operation_key text NOT NULL,
    attempt       integer NOT NULL CHECK (attempt > 0),
    kind          text NOT NULL,
    handling      text NOT NULL CHECK (handling IN ('answered', 'dropped_before_processing', 'reply_lost')),
    received_at   timestamptz NOT NULL,
    PRIMARY KEY (run_id, operation_key, attempt)
);

GRANT USAGE ON SCHEMA public TO rush_provider, rush_verify;
GRANT SELECT, INSERT ON scenarios, operations, authorizations, settlements, attempts TO rush_provider;
GRANT SELECT ON scenarios, operations, authorizations, settlements, attempts, schema_migrations TO rush_verify;
GRANT SELECT ON schema_migrations TO rush_provider;
