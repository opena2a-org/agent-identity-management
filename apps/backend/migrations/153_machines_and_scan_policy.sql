-- Migration 153: enrolled machines, their enrolment tokens, and one scan
-- policy per organization.
--
-- machines holds one row per enrolled installation of a tool. It is a record
-- of an installation and not of a person: the organization it enrolled into,
-- the public key the machine made (32 bytes, Ed25519), the name the machine
-- gave itself, the tools and versions it reported as a JSON array of
-- {"name", "version"}, when it was first and last seen, and its state
-- ('active', 'suspended' or 'removed'). It holds no user, no host name the
-- machine did not send as its name, and no address.
--
-- machine_enrollment_tokens holds what admits a machine: the SHA-256 of a
-- token an administrator minted (never the token), how many machines it may
-- admit (max_uses), how many it has admitted (uses), and when it stops
-- admitting (expires_at).
--
-- organization_scan_policies holds at most one row per organization: the
-- policy document served to its enrolled machines and the document's version,
-- which goes up by one with every write. The document is kept as the text the
-- server wrote (compact JSON), so that its hash is the same at every read. An
-- organization with no row has the empty policy, version 0.
--
-- Rows written: none. This migration only adds three tables and one index; it
-- changes no existing table and no existing row. Re-running it keeps the
-- tables, the index and every row.
--
-- Undone by a later migration that drops the three tables; the machines, the
-- tokens' hashes and the policies are lost by that, and no other data.

CREATE TABLE IF NOT EXISTS machine_enrollment_tokens (
    id              UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    token_hash      BYTEA NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    max_uses        INTEGER NOT NULL CHECK (max_uses > 0),
    uses            INTEGER NOT NULL DEFAULT 0 CHECK (uses >= 0 AND uses <= max_uses),
    expires_at      TIMESTAMPTZ NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS machines (
    id              UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    public_key      BYTEA NOT NULL UNIQUE CHECK (octet_length(public_key) = 32),
    name            TEXT NOT NULL CHECK (char_length(name) <= 200),
    tools           JSONB NOT NULL DEFAULT '[]',
    first_seen_at   TIMESTAMPTZ NOT NULL,
    last_seen_at    TIMESTAMPTZ NOT NULL,
    state           TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'suspended', 'removed'))
);

CREATE INDEX IF NOT EXISTS idx_machines_organization
    ON machines (organization_id, first_seen_at);

CREATE TABLE IF NOT EXISTS organization_scan_policies (
    organization_id UUID PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
    version         BIGINT NOT NULL CHECK (version > 0),
    document        TEXT NOT NULL,
    updated_at      TIMESTAMPTZ NOT NULL
);
