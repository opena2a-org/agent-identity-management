-- Migration 151: the revocation list entries of agents that were deleted.
--
-- deleted_agent_revocations holds one row per deleted agent: the agent's id
-- and the time its entry on the issuer's revocation list counts from. The
-- statement that deletes an agent's row writes it, so the agent stays on the
-- signed list (GET /.well-known/atp/revocations) and on GET
-- /api/v1/revocations once its row in agents is gone. revoked_at is the
-- agent's own agents.revoked_at when it was revoked before it was deleted, and
-- else the database's clock at the delete.
--
-- agent_id does not reference agents: the row it names is gone. The table
-- holds no organization, no name and no other column, because nothing else
-- belongs on a public list. The hourly cleanup removes a row once it is older
-- than two entry lives of the list; the list reads a row for one.
--
-- Rows written: none. An agent deleted before this migration has no row here
-- and is not listed.
--
-- Re-running this migration keeps the table, the index and every row.
--
-- Undone by a later migration that drops deleted_agent_revocations; the
-- entries of deleted agents leave both lists with it, and no other data is
-- lost by that.

CREATE TABLE IF NOT EXISTS deleted_agent_revocations (
    agent_id   UUID PRIMARY KEY,
    revoked_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_deleted_agent_revocations_revoked_at
    ON deleted_agent_revocations (revoked_at, agent_id);
