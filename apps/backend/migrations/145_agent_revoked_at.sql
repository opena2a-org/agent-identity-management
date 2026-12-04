-- Migration 145: the time an agent was revoked, and the number of the issuer's
-- revocation list.
--
-- agents.revoked_at is the time of a revocation by the database's clock. It is
-- written with the status, by the statement that revokes the agent, and it is
-- NULL for an agent that is not revoked. The issuer's signed revocation list
-- (GET /.well-known/atp/revocations) dates an entry by it and reads the
-- entries that are still alive through idx_agents_revoked_at.
--
-- issuer_revocation_list_head holds one row: the number of the last list
-- built. Every build adds one under the row's lock, so the number rises across
-- restarts and across servers on one database. It starts at this migration's
-- time in milliseconds.
--
-- Rows written: only rows of agents with status 'revoked', and of those only
-- the new column. A row whose updated_at is within the last day gets this
-- migration's time, so its entry stays one full entry life from here; an older
-- row gets its updated_at. The trigger that sets updated_at on every write to
-- agents is off for that one statement, inside this migration's transaction,
-- so updated_at keeps its value on every row. No other row changes.
--
-- Re-running this migration keeps the column, the index, the table, every
-- revoked_at already set and the number.
--
-- Undone by a later migration that drops idx_agents_revoked_at,
-- agents.revoked_at and issuer_revocation_list_head; no other data is lost by
-- that.

ALTER TABLE agents ADD COLUMN IF NOT EXISTS revoked_at TIMESTAMPTZ;

ALTER TABLE agents DISABLE TRIGGER update_agents_updated_at;

UPDATE agents
   SET revoked_at = CASE
           WHEN updated_at > NOW() - INTERVAL '1 day' THEN NOW()
           ELSE updated_at
       END
 WHERE status = 'revoked'
   AND revoked_at IS NULL;

ALTER TABLE agents ENABLE TRIGGER update_agents_updated_at;

CREATE INDEX IF NOT EXISTS idx_agents_revoked_at
    ON agents (revoked_at, id)
    WHERE status = 'revoked';

CREATE TABLE IF NOT EXISTS issuer_revocation_list_head (
    only_row BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (only_row),
    number   BIGINT NOT NULL
);

INSERT INTO issuer_revocation_list_head (only_row, number)
VALUES (TRUE, (EXTRACT(EPOCH FROM NOW()) * 1000)::BIGINT)
ON CONFLICT (only_row) DO NOTHING;
