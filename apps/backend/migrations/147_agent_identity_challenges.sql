-- Migration 147: the challenges an agent signs to show a relying party that it
-- holds its key (AIP section 5.1).
--
-- POST /api/v1/agents/:id/challenge stores one row per challenge it issues,
-- under the challenge's nonce, valid for five minutes.
-- POST /api/v1/agents/:id/challenge/verify accepts a response only to a
-- challenge that has a row here, and sets used_at when it does. used_at is
-- never cleared, so a nonce is accepted once.
--
-- An expired row is deleted by the expiration cleanup job that runs every five
-- minutes. A response to a deleted row is refused as expired, by the expiresAt
-- its challenge carries.
--
-- Re-running this migration keeps the table and the index.

CREATE TABLE IF NOT EXISTS agent_identity_challenges (
    nonce           TEXT PRIMARY KEY CHECK (char_length(nonce) = 22),
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    agent_id        UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    challenge       TEXT NOT NULL CHECK (char_length(challenge) = 43),
    agent_did       TEXT NOT NULL,
    issuer_did      TEXT NOT NULL,
    issued_at       TIMESTAMPTZ NOT NULL,
    expires_at      TIMESTAMPTZ NOT NULL,
    used_at         TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_agent_identity_challenges_expires_at
    ON agent_identity_challenges (expires_at);
