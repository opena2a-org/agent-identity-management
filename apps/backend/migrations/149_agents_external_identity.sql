-- Migration 149: the outside identity of an enrolled agent, in typed columns.
--
-- A workload enrolment (POST /api/v1/workload/enroll) makes an agent from a
-- token its platform signed, under a stored rule. The agent's metadata holds,
-- under "workloadEnrollment", the token's issuer, the token's subject and the
-- id of the rule. This migration adds three nullable columns to agents that
-- hold the same three values:
--
--   external_issuer    the issuer (iss) of the token that enrolled the agent
--   external_subject   the subject (sub) of that token
--   enrollment_rule_id the id of the workload enrolment rule that accepted it
--
-- All three are NULL for an agent no enrolment made. The token's text is in no
-- column. enrollment_rule_id is the id as the enrolment wrote it: it is not a
-- foreign key, so it keeps its value when the rule is deleted, as the metadata
-- does.
--
-- idx_agents_external_identity serves the read of one organization's agents by
-- issuer and subject (GET /api/v1/agents?externalIssuer=&externalSubject=).
-- idx_agents_enrollment_rule_id serves the read of the agents one rule made.
--
-- Rows written: only rows of agents whose metadata holds "workloadEnrollment"
-- as an object with a text issuer, a text subject and a rule id in the form of
-- a UUID, and of those only the three new columns, copied from the metadata.
-- The metadata is not changed. The trigger that sets updated_at on every write
-- to agents is off for that one statement, inside this migration's
-- transaction, so updated_at keeps its value on every row. No other row
-- changes.
--
-- Re-running this migration keeps the columns, the indexes and every value
-- already set.
--
-- Undone by a later migration that drops the two indexes and the three
-- columns; the metadata still holds the three values.

ALTER TABLE agents ADD COLUMN IF NOT EXISTS external_issuer TEXT;
ALTER TABLE agents ADD COLUMN IF NOT EXISTS external_subject TEXT;
ALTER TABLE agents ADD COLUMN IF NOT EXISTS enrollment_rule_id UUID;

ALTER TABLE agents DISABLE TRIGGER update_agents_updated_at;

UPDATE agents
   SET external_issuer    = metadata->'workloadEnrollment'->>'issuer',
       external_subject   = metadata->'workloadEnrollment'->>'subject',
       enrollment_rule_id = (metadata->'workloadEnrollment'->>'ruleId')::uuid
 WHERE external_issuer IS NULL
   AND external_subject IS NULL
   AND enrollment_rule_id IS NULL
   AND jsonb_typeof(metadata->'workloadEnrollment') = 'object'
   AND jsonb_typeof(metadata->'workloadEnrollment'->'issuer') = 'string'
   AND jsonb_typeof(metadata->'workloadEnrollment'->'subject') = 'string'
   AND jsonb_typeof(metadata->'workloadEnrollment'->'ruleId') = 'string'
   AND metadata->'workloadEnrollment'->>'ruleId'
       ~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$';

ALTER TABLE agents ENABLE TRIGGER update_agents_updated_at;

CREATE INDEX IF NOT EXISTS idx_agents_external_identity
    ON agents (organization_id, external_issuer, external_subject)
    WHERE external_issuer IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_agents_enrollment_rule_id
    ON agents (enrollment_rule_id)
    WHERE enrollment_rule_id IS NOT NULL;
