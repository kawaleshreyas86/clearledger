-- ClearLedger initial schema (Phase 2)
-- Financial rule: all monetary amounts are stored as exact BIGINT minor units
-- (e.g., $10.50 -> 1050 cents). Floating-point types are never used for money.

CREATE TABLE accounts (
    id            UUID        PRIMARY KEY,
    owner_id      VARCHAR(64) NOT NULL,
    account_type  VARCHAR(16) NOT NULL CHECK (account_type IN ('USER', 'SYSTEM')),
    currency      CHAR(3)     NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    balance_minor BIGINT      NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),

    -- Defense-in-depth: even if application code has a bug, PostgreSQL refuses
    -- to let a USER account go negative. SYSTEM treasury/mint accounts may go negative.
    CONSTRAINT chk_user_non_negative_balance
        CHECK (account_type = 'SYSTEM' OR balance_minor >= 0)
);

CREATE INDEX idx_accounts_owner_id ON accounts (owner_id);

CREATE TABLE ledger_transactions (
    id              UUID         PRIMARY KEY,
    idempotency_key VARCHAR(128) NOT NULL UNIQUE,
    currency        CHAR(3)      NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    amount_minor    BIGINT       NOT NULL CHECK (amount_minor > 0),
    status          VARCHAR(16)  NOT NULL DEFAULT 'POSTED' CHECK (status IN ('POSTED')),
    metadata        JSONB        NOT NULL DEFAULT '{}'::jsonb,
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT now()
);

-- Strict double-entry ledger: immutable append-only log.
-- Every transfer produces exactly one DEBIT and one CREDIT entry of equal amount_minor.
CREATE TABLE ledger_entries (
    id                  BIGSERIAL   PRIMARY KEY,
    transaction_id      UUID        NOT NULL REFERENCES ledger_transactions(id),
    account_id          UUID        NOT NULL REFERENCES accounts(id),
    direction           VARCHAR(6)  NOT NULL CHECK (direction IN ('DEBIT', 'CREDIT')),
    amount_minor        BIGINT      NOT NULL CHECK (amount_minor > 0),
    balance_after_minor BIGINT      NOT NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Supports O(1) keyset-paginated account statements (WHERE account_id = $1 AND id < $2 ORDER BY id DESC).
CREATE INDEX idx_ledger_entries_account_id_desc ON ledger_entries (account_id, id DESC);
CREATE INDEX idx_ledger_entries_transaction_id  ON ledger_entries (transaction_id);

-- Idempotency state machine: guarantees zero double-charges under network retries and
-- concurrent multi-pod duplicate requests.
CREATE TABLE idempotency_keys (
    key           VARCHAR(128) PRIMARY KEY,
    request_hash  CHAR(64)     NOT NULL,
    status        VARCHAR(16)  NOT NULL CHECK (status IN ('IN_PROGRESS', 'COMPLETED')),
    response_code INT,
    response_body JSONB,
    created_at    TIMESTAMPTZ  NOT NULL DEFAULT now(),
    expires_at    TIMESTAMPTZ  NOT NULL
);

CREATE INDEX idx_idempotency_keys_expires_at ON idempotency_keys (expires_at);

-- Transactional Outbox: committed atomically alongside ledger writes so events are
-- never lost between PostgreSQL and Apache Kafka (eliminates the Dual-Write Problem).
CREATE TABLE outbox_events (
    id           BIGSERIAL   PRIMARY KEY,
    aggregate_id UUID        NOT NULL, -- Kafka partition key (from_account_id)
    event_type   VARCHAR(64) NOT NULL,
    payload      JSONB       NOT NULL,
    status       VARCHAR(16) NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'PUBLISHED', 'FAILED')),
    attempts     INT         NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at TIMESTAMPTZ
);

-- Partial index keeps outbox relay polling O(1) even with millions of historical PUBLISHED rows.
CREATE INDEX idx_outbox_pending ON outbox_events (id) WHERE status = 'PENDING';

-- Owned by the Risk & Audit Kafka Consumer Group: guarantees effectively-once
-- processing even under Kafka at-least-once redelivery or consumer rebalances.
CREATE TABLE processed_events (
    event_id     BIGINT      PRIMARY KEY,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE risk_alerts (
    id         BIGSERIAL   PRIMARY KEY,
    account_id UUID        NOT NULL REFERENCES accounts(id),
    event_id   BIGINT      NOT NULL,
    rule_name  VARCHAR(64) NOT NULL,
    details    JSONB       NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_risk_alerts_account_created ON risk_alerts (account_id, created_at DESC);
