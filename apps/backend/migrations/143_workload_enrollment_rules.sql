-- Migration 143: workload enrolment rules.
--
-- A workload enrolment rule is how an organization states which outside signer
-- the server believes for a program that starts with no person present. A rule
-- names the issuer, the claim that tells which tenant at that issuer a token
-- belongs to (tenant_claim) and the value that means this organization
-- (tenant_value), any further claims that must match exactly (claim_matches),
-- and the public keys of the issuer as a JWK Set (key_set). A signer that
-- serves many tenants proves only that a token came from its platform, so the
-- tenant claim is required and not empty.
--
-- source is 'environment' for the one rule the install writes from its
-- environment, and 'admin' for a rule an administrator writes. owner_user_id
-- is the administrator the rule belongs to; it is set to NULL when that
-- account is deleted, and a rule with no owner admits nobody until an
-- administrator takes it over.
--
-- This migration only adds a table; it changes no existing row. Re-running it
-- keeps the table and the index.

CREATE TABLE IF NOT EXISTS workload_enrollment_rules (
    id              UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    issuer          TEXT NOT NULL,
    tenant_claim    TEXT NOT NULL CHECK (tenant_claim <> ''),
    tenant_value    TEXT NOT NULL CHECK (tenant_value <> ''),
    claim_matches   JSONB NOT NULL DEFAULT '{}',
    key_set         JSONB NOT NULL,
    capabilities    TEXT[] NOT NULL DEFAULT '{}',
    owner_user_id   UUID REFERENCES users(id) ON DELETE SET NULL,
    source          TEXT NOT NULL CHECK (source IN ('environment', 'admin')),
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (organization_id, name)
);

CREATE INDEX IF NOT EXISTS idx_workload_enrollment_rules_issuer
    ON workload_enrollment_rules (issuer);
