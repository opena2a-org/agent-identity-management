-- Migration 152: a capability violation carries where the attempt came from
-- and the penalty that was applied to the stored trust score.
--
-- cause_kind, cause_ref and cause_standing hold the cause a request stated for
-- the attempt. cause_kind is one of agent_plan (the agent's own plan),
-- read_content (content the agent read), tool_result, tool_server,
-- other_agent and human_session (a person's session); cause_ref is the
-- reference the request gave, stored as reported; cause_standing is
-- 'verified' only when the reference is an identity the service verified by a
-- credential in the same request, and 'unproven' otherwise. All three are
-- NULL on a record whose request stated no cause, which reads "not stated".
--
-- applied_penalty is the change the handling of the violation made to
-- agents.trust_score, on that column's 0.0 to 1.0 scale: negative when the
-- score fell, 0 when no change landed. The service writes 0 with the record
-- and the change only after the score was stored. trust_score_impact stays
-- what it was, the deduction the recording rule names, and is no longer what
-- the API shows as the penalty.
--
-- Rows written: none. A record written before this migration keeps NULL in
-- all four columns: its cause was not stated, and whether its
-- trust_score_impact landed was not recorded.
--
-- No score, count or trigger is changed.
--
-- Re-running this migration keeps the columns, the constraints and every row.
--
-- Undone by a later migration that drops the four columns and the two
-- constraints; the causes and applied penalties recorded since are lost by
-- that, and nothing else.

ALTER TABLE capability_violations
    ADD COLUMN IF NOT EXISTS cause_kind VARCHAR(32),
    ADD COLUMN IF NOT EXISTS cause_ref TEXT,
    ADD COLUMN IF NOT EXISTS cause_standing VARCHAR(16),
    ADD COLUMN IF NOT EXISTS applied_penalty NUMERIC(6,4);

ALTER TABLE capability_violations
    DROP CONSTRAINT IF EXISTS capability_violations_cause_kind_check;
ALTER TABLE capability_violations
    ADD CONSTRAINT capability_violations_cause_kind_check CHECK (
        cause_kind IS NULL OR cause_kind IN (
            'agent_plan', 'read_content', 'tool_result',
            'tool_server', 'other_agent', 'human_session'
        )
    );

ALTER TABLE capability_violations
    DROP CONSTRAINT IF EXISTS capability_violations_cause_standing_check;
ALTER TABLE capability_violations
    ADD CONSTRAINT capability_violations_cause_standing_check CHECK (
        (cause_kind IS NULL AND cause_ref IS NULL AND cause_standing IS NULL)
        OR (cause_kind IS NOT NULL AND cause_standing IN ('unproven', 'verified'))
    );
