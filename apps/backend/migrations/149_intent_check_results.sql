-- Migration 149: the answer of the intent check, kept beside the decision it
-- was made for.
--
-- Step 5 of the authorization engine asks a local model for the intent class of
-- a HIGH or MEDIUM risk request that steps 1 to 4 allowed. It runs detached,
-- after the decision row in access_attestations is written, and blocks nothing.
-- FGAEngine.recordIntentCheck writes one row here per check that ran. A check
-- that was skipped (LOW risk) or dropped (worker queue full, or the server
-- shutting down) has no row.
--
-- attestation_id names the decision row. It is NULL when that row could not be
-- written. organization_id is the agent's organization at the time of the check;
-- every read of this table names one organization.
--
--   status         classified: the model gave a usable answer
--                  abstain:    the model answered without one
--                  fail_open:  the model could not be asked
--   intent_class   the attack class; '' for a benign answer or an abstain
--                  without a class, 'unknown' when there was no usable answer
--   agreement      whether a classified answer agrees with the allow of steps
--                  1 to 4: agree (benign), disagree (an attack class), or none
--                  for any other status
--   model_version  NULL until the model's answer names its version. Nothing
--                  writes it today.
--
-- The table holds no request body, no resource and no prompt. The server only
-- inserts into it: no statement updates or deletes a row.
--
-- Rows are kept as long as those of access_attestations: a row goes when its
-- decision row is deleted, and not before. Nothing deletes rows of
-- access_attestations by age, so nothing does here. Like that table, this one
-- has no reference to agents or organizations, so a row outlives both.
--
-- Re-running this migration keeps the table and its indexes.

CREATE TABLE IF NOT EXISTS intent_check_results (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    attestation_id  UUID REFERENCES access_attestations(id) ON DELETE CASCADE,
    agent_id        UUID NOT NULL,
    organization_id UUID NOT NULL,
    risk_tier       TEXT NOT NULL,
    mode            TEXT NOT NULL,
    status          TEXT NOT NULL CHECK (status IN ('classified', 'abstain', 'fail_open')),
    intent_class    TEXT NOT NULL,
    confidence      DOUBLE PRECISION NOT NULL CHECK (confidence >= 0 AND confidence <= 1),
    agreement       TEXT NOT NULL CHECK (agreement IN ('agree', 'disagree', 'none')),
    latency_ms      BIGINT NOT NULL,
    model_version   TEXT,
    checked_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_intent_check_results_organization
    ON intent_check_results (organization_id, checked_at DESC);
CREATE INDEX IF NOT EXISTS idx_intent_check_results_attestation
    ON intent_check_results (attestation_id);
