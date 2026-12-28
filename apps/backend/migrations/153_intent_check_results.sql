-- Migration 153: the intent check's answer, kept beside the access decision it
-- was made for.
--
-- Step 5 of the authorization engine asks the intent daemon for the intent
-- class of a HIGH or MEDIUM risk request, detached, after the decision is
-- made. The answer blocks nothing. The engine's worker writes one row here for
-- each check that reached the daemon call, when the answer arrives.
--
-- Append-only: the engine inserts a row and never updates or deletes one.
--
--   attestation_id   the access_attestations row of the decision, or NULL when
--                    that row was not written
--   agent_id         the agent the request named
--   organization_id  the agent's organization, read from the agents row by the
--                    statement that inserts
--   risk_tier        the policy risk level that sent the request to the check
--   mode             how the check ran; the engine writes 'async'
--   status           'classified', 'abstain' or 'fail_open'
--   intent_class     the class the daemon named, the empty text for a benign
--                    answer, 'unknown' when there was no usable answer
--   confidence       the daemon's confidence, 0 when there was no usable answer
--   agreement        the answer against the allow of steps 1 to 4: 'agree' for
--                    a classified benign answer, 'disagree' for a classified
--                    class, 'none' for any other status
--   latency_ms       how long the daemon call took
--   model_version    the model version the daemon's answer names; the answer
--                    names none today, so the engine leaves the empty text
--   checked_at       when the row was written
--
-- A row holds no request body, no resource path, no attribute name and nothing
-- that was sent to the daemon.
--
-- Retention: nothing in this repository deletes a row of access_attestations,
-- so nothing deletes a row here. A row goes with the decision row it names
-- when a deployment removes that one, and with its organization.
--
-- Rows written: none by a statement of this migration.
--
-- Re-running this migration keeps the table, its indexes and every row.
--
-- Undone by a later migration that drops intent_check_results; the kept
-- answers are lost by that, and no row of access_attestations changes.

CREATE TABLE IF NOT EXISTS intent_check_results (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    attestation_id  UUID REFERENCES access_attestations(id) ON DELETE CASCADE,
    agent_id        UUID NOT NULL,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    risk_tier       TEXT NOT NULL,
    mode            TEXT NOT NULL,
    status          TEXT NOT NULL CHECK (status IN ('classified', 'abstain', 'fail_open')),
    intent_class    TEXT NOT NULL DEFAULT '' CHECK (char_length(intent_class) <= 128),
    confidence      DOUBLE PRECISION NOT NULL DEFAULT 0 CHECK (confidence >= 0 AND confidence <= 1),
    agreement       TEXT NOT NULL CHECK (agreement IN ('agree', 'disagree', 'none')),
    latency_ms      BIGINT NOT NULL DEFAULT 0 CHECK (latency_ms >= 0),
    model_version   TEXT NOT NULL DEFAULT '',
    checked_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_intent_check_results_organization
    ON intent_check_results (organization_id, checked_at DESC);

CREATE INDEX IF NOT EXISTS idx_intent_check_results_attestation
    ON intent_check_results (attestation_id);
