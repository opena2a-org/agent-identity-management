-- Migration 153: enrolled machines, their enrolment tokens, and the
-- organization's scan policy.
--
-- A machine is one installation of the tools that enrolled with an
-- organization. Its row holds the organization, the public key the machine
-- made (public_key, the base64 of an Ed25519 public key), the name the machine
-- gave, the tools and versions it reported (tools, a JSON array of
-- {"name", "version"}), when it was first and last seen, and its state. It
-- holds no user, no host name and no address: the name is whatever the machine
-- chose to send. No tool is named in the schema, so a scanner, a secrets tool
-- and a browser extension enrol with the same row.
--
-- A machine enrolment token admits machines to one organization. It can be
-- used max_uses times and until expires_at. Only the SHA-256 of the token text
-- is stored (token_hash, 32 bytes), never the token.
--
-- organization_scan_policies holds at most one row per organization: the
-- ignores, the waivers and the thresholds its enrolled tools read, with a
-- version that grows by one on every change. An organization with no row has
-- the empty policy.
--
-- This migration only adds tables; it changes no existing row and adds no
-- column to an existing table. Re-running it keeps the tables and the indexes.
-- A later migration that drops the three tables undoes it.

CREATE TABLE IF NOT EXISTS machines (
    id              UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    public_key      TEXT NOT NULL CHECK (public_key <> ''),
    name            TEXT NOT NULL CHECK (name <> ''),
    tools           JSONB NOT NULL DEFAULT '[]',
    first_seen_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    state           TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'suspended', 'removed')),
    UNIQUE (organization_id, public_key)
);

CREATE TABLE IF NOT EXISTS machine_enrollment_tokens (
    id              UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    token_hash      BYTEA NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    max_uses        INTEGER NOT NULL CHECK (max_uses > 0),
    uses            INTEGER NOT NULL DEFAULT 0 CHECK (uses >= 0 AND uses <= max_uses),
    expires_at      TIMESTAMPTZ NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_machine_enrollment_tokens_organization
    ON machine_enrollment_tokens (organization_id);

CREATE TABLE IF NOT EXISTS organization_scan_policies (
    organization_id UUID PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
    version         INTEGER NOT NULL CHECK (version > 0),
    ignores         JSONB NOT NULL DEFAULT '[]',
    waivers         JSONB NOT NULL DEFAULT '[]',
    thresholds      JSONB NOT NULL DEFAULT '{}',
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
