-- Migration 149: finished tasks reported by a client of another organization.
--
-- The client of an A2A task reports its state. When the remote agent belongs
-- to another organization, that report is the word of one side only. This
-- table counts such reports apart from the agent's own figures: one row for
-- each remote agent, with the tasks a client of another organization reported
-- COMPLETED (tasks_completed) and FAILED or CANCELLED (tasks_failed). A task
-- is counted once, in the transaction that stores its final state.
--
-- No trust score and no agent card reads this table. They read
-- a2a_trust_scores and a2a_peer_trust, which such a report does not write for
-- the remote agent.
--
-- The table starts empty: tasks that are already final are not counted here,
-- and stored counters are not recomputed. Deleting the agent deletes its row.
--
-- This migration only adds a table. Re-running it keeps the table and its
-- rows. A later migration that drops the table undoes it.

CREATE TABLE IF NOT EXISTS a2a_cross_org_task_reports (
    agent_id        UUID PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    tasks_completed INTEGER NOT NULL DEFAULT 0,
    tasks_failed    INTEGER NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
