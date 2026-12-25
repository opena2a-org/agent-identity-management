-- Migration 148: the security context step 3 of the authorization engine reads.
--
-- FGAEngine.fetchASCRiskSummary reads one row per agent from this table when a
-- policy of the agent has context rules (fga_policies.context_rules), and again
-- to put the scan verdict, the drift score and the alert count on the decision
-- span.
--
-- No route and no job writes a row yet. An agent without a row is decided as
-- before: a policy with context rules denies the call with the status
-- "unavailable", unless its rules say onUnavailable: "allow". A policy without
-- context rules does not read the table for its decision.
--
-- The five columns the engine scans into plain values are NOT NULL with a
-- default. atx_trust_level may be NULL: the engine reads
-- COALESCE(atx_trust_level, atc_trust_level). source names what wrote the row,
-- and updated_at when.
--
-- A row is removed with its agent. Re-running this migration keeps the table.

CREATE TABLE IF NOT EXISTS agent_security_contexts (
    agent_id        UUID PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    overall_risk    TEXT NOT NULL DEFAULT 'unknown',
    drift_score     DOUBLE PRECISION NOT NULL DEFAULT 0,
    active_alerts   INTEGER NOT NULL DEFAULT 0,
    atc_trust_level INTEGER NOT NULL DEFAULT 0,
    atx_trust_level INTEGER,
    scan_verdict    TEXT NOT NULL DEFAULT 'unknown',
    source          TEXT NOT NULL DEFAULT 'unknown',
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
