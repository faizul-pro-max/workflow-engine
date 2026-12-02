-- 0001_init: initial schema for the workflow engine (PLAN.MD WP4).
-- Every statement is idempotent; the runner additionally records applied versions in schema_migrations.

CREATE TABLE IF NOT EXISTS workflow_definitions (
  workflow_id     TEXT        NOT NULL,
  version         INT         NOT NULL,
  tenant_id       TEXT        NOT NULL DEFAULT '',
  definition_json JSONB       NOT NULL,
  created_at      TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (workflow_id, version)
);

CREATE TABLE IF NOT EXISTS workflow_instances (
  instance_id      TEXT        PRIMARY KEY,
  tenant_id        TEXT        NOT NULL DEFAULT '',
  entity_type      TEXT        NOT NULL DEFAULT '',
  entity_id        TEXT        NOT NULL DEFAULT '',
  workflow_id      TEXT        NOT NULL,
  workflow_version INT         NOT NULL,
  current_state    TEXT        NOT NULL,
  status           TEXT        NOT NULL,
  version          BIGINT      NOT NULL,
  state_seq        BIGINT      NOT NULL DEFAULT 0,
  created_by       TEXT        NOT NULL,
  entity_context   JSONB       NOT NULL DEFAULT '{}'::jsonb,
  created_at       TIMESTAMPTZ NOT NULL,
  updated_at       TIMESTAMPTZ NOT NULL,
  FOREIGN KEY (workflow_id, workflow_version) REFERENCES workflow_definitions (workflow_id, version)
);

CREATE INDEX IF NOT EXISTS idx_instances_entity ON workflow_instances (entity_type, entity_id, created_at);

CREATE TABLE IF NOT EXISTS approval_votes (
  vote_id       TEXT        PRIMARY KEY,
  instance_id   TEXT        NOT NULL REFERENCES workflow_instances (instance_id),
  round_key     TEXT        NOT NULL,
  transition_id TEXT        NOT NULL,
  from_state    TEXT        NOT NULL,
  actor_id      TEXT        NOT NULL,
  roles         JSONB       NOT NULL DEFAULT '[]'::jsonb,
  decision      TEXT        NOT NULL,
  comment       TEXT        NOT NULL DEFAULT '',
  voted_at      TIMESTAMPTZ NOT NULL,
  CONSTRAINT uq_votes_round_actor UNIQUE (instance_id, round_key, actor_id)
);

-- Supports GetInstance's ordered vote load (the unique index leads with instance_id but not voted_at).
CREATE INDEX IF NOT EXISTS idx_votes_instance ON approval_votes (instance_id, voted_at, vote_id);

CREATE TABLE IF NOT EXISTS audit_logs (
  event_id     TEXT        PRIMARY KEY,
  instance_id  TEXT        NOT NULL,
  payload_json JSONB       NOT NULL,
  occurred_at  TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_audit_instance ON audit_logs (instance_id, occurred_at, event_id);

CREATE TABLE IF NOT EXISTS outbox_events (
  message_id    TEXT        PRIMARY KEY,
  instance_id   TEXT        NOT NULL,
  event_type    TEXT        NOT NULL,
  payload       JSONB       NOT NULL,
  status        TEXT        NOT NULL,
  attempts      INT         NOT NULL DEFAULT 0,
  max_attempts  INT         NOT NULL,
  next_retry_at TIMESTAMPTZ NOT NULL,
  locked_until  TIMESTAMPTZ NULL,
  last_error    TEXT        NOT NULL DEFAULT '',
  created_at    TIMESTAMPTZ NOT NULL,
  updated_at    TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_outbox_pending ON outbox_events (status, next_retry_at);
CREATE INDEX IF NOT EXISTS idx_outbox_locked ON outbox_events (status, locked_until);
