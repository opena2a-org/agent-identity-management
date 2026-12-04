-- Migration 144: the workload tokens that enrolled.
--
-- POST /api/v1/workload/enroll accepts a platform's signed token once. Each
-- token that enrolled an agent leaves one row here: the SHA-256 of the token
-- text (token_hash, 32 bytes), never the token; the rule that accepted it
-- (rule_id); the token's own expiry (expires_at); and when it was used
-- (used_at). A second enrolment with the same token finds the row and is
-- refused. The expiration cleanup deletes a row once its token can no longer
-- be accepted, some time after expires_at.
--
-- This migration only adds a table; it changes no existing row. Re-running it
-- keeps the table and the index. A later migration that drops the table undoes
-- it.

CREATE TABLE IF NOT EXISTS workload_enrollment_tokens (
    token_hash BYTEA PRIMARY KEY CHECK (octet_length(token_hash) = 32),
    rule_id    UUID NOT NULL REFERENCES workload_enrollment_rules(id) ON DELETE CASCADE,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at    TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_workload_enrollment_tokens_expires_at
    ON workload_enrollment_tokens (expires_at);
