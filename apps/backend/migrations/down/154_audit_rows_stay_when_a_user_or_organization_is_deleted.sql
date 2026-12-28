-- Down script of migration 154: puts back ON DELETE CASCADE on the five foreign
-- keys of audit_logs and verification_events, and removes the triggers, the
-- functions and the index migration 154 added.
--
-- Neither `migrate up` nor the server's own migration step reads this folder.
-- Apply it by hand, as the role that owns the tables, from apps/backend:
--
--   psql "$DATABASE_URL" -v ON_ERROR_STOP=1 --single-transaction \
--     -f migrations/down/154_audit_rows_stay_when_a_user_or_organization_is_deleted.sql
--
-- It removes the row of migration 154 from schema_migrations, so a later
-- `migrate up`, or a later start of a server that runs migrations, applies
-- migration 154 again. Keep such a server stopped, or on a build without
-- migration 154, for as long as the cascades are wanted.
--
-- It deletes and rewrites no row of audit_logs or verification_events. A row
-- that lost its user, organization, agent or MCP server while migration 154 was
-- applied stays as it is, and the text cleared from it is not brought back.
-- While such rows exist:
--
-- - organization_id of that table keeps accepting NULL (a NOTICE says so);
-- - the check that requires exactly one of agent_id and mcp_server_id is added
--   NOT VALID, so it holds for rows written or changed from then on and the
--   rows with neither are kept (a NOTICE says so).
--
-- After it, a delete of a user, organization, agent or MCP server again deletes
-- the audit log and verification event rows that refer to it, and the server
-- again writes missing_migration=cascading_foreign_key_replacement at start.

DROP TRIGGER IF EXISTS trg_user_delete_text_about_user_is_cleared ON users;
DROP FUNCTION IF EXISTS user_delete_clears_text_about_user();
DROP TRIGGER IF EXISTS trg_user_delete_clears_verification_initiator ON users;
DROP FUNCTION IF EXISTS user_delete_clears_verification_initiator();

DROP FUNCTION IF EXISTS deleted_user_held_in(jsonb, text, text, text, boolean, text[]);
DROP FUNCTION IF EXISTS deleted_user_search_literal(text);
DROP FUNCTION IF EXISTS deleted_user_search_text(jsonb);

DROP TRIGGER IF EXISTS trg_verification_event_needs_a_target ON verification_events;
DROP FUNCTION IF EXISTS verification_event_needs_a_target();

DROP TRIGGER IF EXISTS trg_verification_event_clears_text_with_organization ON verification_events;
DROP FUNCTION IF EXISTS verification_event_clears_text_with_organization();

DROP TRIGGER IF EXISTS trg_audit_log_clears_text_with_reference ON audit_logs;
DROP FUNCTION IF EXISTS audit_log_clears_text_with_reference();
DROP FUNCTION IF EXISTS audit_action_is_plain(text);

DROP INDEX IF EXISTS idx_verification_events_user_initiator;

DO $$
DECLARE
    fk record;
BEGIN
    FOR fk IN
        SELECT c.conrelid::regclass AS tbl, c.conname
        FROM pg_constraint c
        JOIN pg_attribute a
          ON a.attrelid = c.conrelid
         AND a.attnum = c.conkey[1]
        WHERE c.contype = 'f'
          AND cardinality(c.conkey) = 1
          AND (c.conrelid, a.attname::text, c.confrelid) IN (
              ('audit_logs'::regclass,          'organization_id', 'organizations'::regclass),
              ('audit_logs'::regclass,          'user_id',         'users'::regclass),
              ('verification_events'::regclass, 'organization_id', 'organizations'::regclass),
              ('verification_events'::regclass, 'agent_id',        'agents'::regclass),
              ('verification_events'::regclass, 'mcp_server_id',   'mcp_servers'::regclass)
          )
    LOOP
        EXECUTE format('ALTER TABLE %s DROP CONSTRAINT %I', fk.tbl, fk.conname);
    END LOOP;
END
$$;

DO $$
DECLARE
    ck record;
BEGIN
    FOR ck IN
        SELECT c.conname
        FROM pg_constraint c
        WHERE c.contype = 'c'
          AND c.conrelid = 'verification_events'::regclass
          AND (SELECT array_agg(a.attname::text ORDER BY a.attname::text)
               FROM pg_attribute a
               WHERE a.attrelid = c.conrelid
                 AND a.attnum = ANY (c.conkey)) = ARRAY['agent_id', 'mcp_server_id']
    LOOP
        EXECUTE format('ALTER TABLE verification_events DROP CONSTRAINT %I', ck.conname);
    END LOOP;
END
$$;

ALTER TABLE audit_logs
    ADD CONSTRAINT audit_logs_organization_id_fkey
        FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE CASCADE,
    ADD CONSTRAINT audit_logs_user_id_fkey
        FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE verification_events
    ADD CONSTRAINT verification_events_organization_id_fkey
        FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE CASCADE,
    ADD CONSTRAINT verification_events_agent_id_fkey
        FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE CASCADE,
    ADD CONSTRAINT verification_events_mcp_server_id_fkey
        FOREIGN KEY (mcp_server_id) REFERENCES mcp_servers(id) ON DELETE CASCADE,
    ADD CONSTRAINT verification_events_check
        CHECK ((agent_id IS NOT NULL AND mcp_server_id IS NULL)
            OR (agent_id IS NULL AND mcp_server_id IS NOT NULL)) NOT VALID;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM audit_logs WHERE organization_id IS NULL) THEN
        RAISE NOTICE 'audit_logs has rows with no organization: organization_id keeps accepting NULL';
    ELSE
        ALTER TABLE audit_logs ALTER COLUMN organization_id SET NOT NULL;
    END IF;

    IF EXISTS (SELECT 1 FROM verification_events WHERE organization_id IS NULL) THEN
        RAISE NOTICE 'verification_events has rows with no organization: organization_id keeps accepting NULL';
    ELSE
        ALTER TABLE verification_events ALTER COLUMN organization_id SET NOT NULL;
    END IF;

    IF EXISTS (SELECT 1 FROM verification_events WHERE agent_id IS NULL AND mcp_server_id IS NULL) THEN
        RAISE NOTICE 'verification_events has rows with neither an agent nor an MCP server: verification_events_check stays NOT VALID';
    ELSE
        ALTER TABLE verification_events VALIDATE CONSTRAINT verification_events_check;
    END IF;
END
$$;

DELETE FROM schema_migrations
WHERE version = '154_audit_rows_stay_when_a_user_or_organization_is_deleted.sql';
