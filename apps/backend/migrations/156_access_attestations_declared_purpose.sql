-- Migration 156: the purpose an agent declared for an access request, kept in
-- the row of the decision made for it.
--
-- An access request may carry the agent's own statement of what the call is
-- for (POST /api/v1/agents/:id/authorize and POST /api/v1/sdk-api/verifications).
-- This migration adds three nullable columns to access_attestations. The
-- authorization engine fills them, in the statement that writes the row, only
-- when the deployment sets AIM_STORE_DECLARED_PURPOSE=true and the request
-- declared a purpose. In every other case all three are NULL.
--
--   declared_purpose         the statement, as the agent sent it, 1 to 280
--                            characters
--   declared_purpose_ref     the reference to the task or credential it came
--                            from, at most 128 characters, NULL when the
--                            request sent none
--   declared_purpose_source  'request' when the purpose was a member of the
--                            request, 'credential' when it was read from the
--                            ATX the request presented
--
-- The purpose is the agent's own text. It is not verified and no decision is
-- made from it. It may hold whatever the agent was told.
--
-- The intent check's answer for the same decision is the intent_check_results
-- row whose attestation_id is this row's id. That table holds nothing of the
-- purpose.
--
-- Retention: nothing in this repository deletes a row of access_attestations,
-- so a stored purpose stays until the deployment removes the row or clears the
-- columns.
--
-- Rows written: none. Every row already in the table has NULL in the three
-- columns.
--
-- Re-running this migration keeps the columns, their checks and every value.
--
-- Undone by a later migration that drops the three columns; the stored
-- purposes are lost by that, and no other column changes.

ALTER TABLE access_attestations
    ADD COLUMN IF NOT EXISTS declared_purpose TEXT
        CHECK (char_length(declared_purpose) BETWEEN 1 AND 280),
    ADD COLUMN IF NOT EXISTS declared_purpose_ref TEXT
        CHECK (char_length(declared_purpose_ref) <= 128),
    ADD COLUMN IF NOT EXISTS declared_purpose_source TEXT
        CHECK (declared_purpose_source IN ('request', 'credential'));
