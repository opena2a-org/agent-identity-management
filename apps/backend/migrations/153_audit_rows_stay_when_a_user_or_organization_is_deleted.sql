-- Migration 153: audit log rows and verification event rows stay when the user,
-- organization, agent or MCP server they refer to is deleted, and a row that
-- loses its user or its organization no longer holds text about them.
--
-- Five foreign keys had ON DELETE CASCADE, so a delete took the rows with it:
--
--   audit_logs.organization_id           -> organizations(id)
--   audit_logs.user_id                   -> users(id)
--   verification_events.organization_id  -> organizations(id)
--   verification_events.agent_id         -> agents(id)
--   verification_events.mcp_server_id    -> mcp_servers(id)
--
-- Each now has ON DELETE SET NULL: the row stays and the reference becomes NULL.
-- audit_logs.organization_id and verification_events.organization_id were NOT
-- NULL and now accept NULL. The check on verification_events that required
-- exactly one of agent_id and mcp_server_id now requires at most one, so a row
-- can outlive its agent or its MCP server.
--
-- Setting a reference to NULL updates its row, in the statement and the
-- transaction of the delete, so the row's BEFORE UPDATE triggers run there. Two
-- of them and one trigger on users clear the columns that can hold a name, an
-- email address, a network address or other text about the user or the
-- organization:
--
--   audit_logs, when user_id or organization_id becomes NULL:
--     ip_address, user_agent and metadata become NULL. metadata is JSON that
--     many callers write, with no closed list of keys; the sign-in rows hold
--     the user's email in it.
--
--   verification_events, when organization_id becomes NULL:
--     agent_name, mcp_server_name, initiator_id, initiator_name, initiator_ip,
--     location, details, metadata, error_reason, reason and execution_error
--     become NULL.
--
--   verification_events, when a user is deleted (initiator_id has no foreign
--   key, so a trigger on users finds the rows whose initiator_type is 'user'
--   and whose initiator_id is the user):
--     initiator_id, initiator_name, initiator_ip, location, details, metadata,
--     error_reason, reason and execution_error become NULL. agent_name and
--     mcp_server_name stay: the agent or the server is still the
--     organization's.
--
--   verification_events and audit_logs, when a user is deleted, for the rows
--   that hold the user with no reference to the user. An event an agent
--   started and the user approved or denied holds the user's id and name and
--   the reason the user typed in metadata, and a denial's reason in
--   error_reason. An audit row another user or no user wrote can hold the
--   user's id, email or name in metadata. The same trigger on users reads the
--   rows of the user's organization and takes each one whose text columns hold
--   the user's id or email address anywhere, compared without case, or a text
--   value that is the user's name, whole:
--     of an event, initiator_ip, location, details, metadata, error_reason,
--     reason and execution_error become NULL, and initiator_id and
--     initiator_name stay, as they are the agent's;
--     of an audit row, ip_address, user_agent and metadata become NULL, and
--     user_id stays, as that user still exists.
--   An audit row about the user that an administrator wrote (resource_id is
--   the user) keeps resource_id and the rest of its metadata once migration
--   137's trigger has taken user_email and user_name out of it, as before.
--   This read is of every audit row and verification event of the user's
--   organization, once for each deleted user; it is skipped when the
--   organization is deleted in the same statement.
--
-- Every row keeps its id, what happened (action, resource type and id, and for
-- a verification its protocol, type, status, result, error code, scores and
-- drift lists), when it happened, and the ids of the agent, MCP server and
-- organization that still exist.
--
-- No existing row is rewritten or deleted here. Dropping NOT NULL changes the
-- catalog only. Adding a foreign key, a check or an index reads the table once
-- while it is locked. Rows already removed by an earlier cascade are not
-- brought back.
--
-- The existing constraints are found by table and column rather than by name,
-- as in migrations 120, 135 and 140. Re-running this migration drops and
-- re-adds the same constraints and replaces the functions and the triggers.
--
-- migrations/down/153_audit_rows_stay_when_a_user_or_organization_is_deleted.sql
-- puts the five cascades back. Neither `migrate up` nor the server's own
-- migration step reads that folder; its first lines say how to apply it.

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

-- The check that names agent_id and mcp_server_id, and no other column.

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
    ALTER COLUMN organization_id DROP NOT NULL,
    ADD CONSTRAINT audit_logs_organization_id_fkey
        FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE SET NULL,
    ADD CONSTRAINT audit_logs_user_id_fkey
        FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE verification_events
    ALTER COLUMN organization_id DROP NOT NULL,
    ADD CONSTRAINT verification_events_organization_id_fkey
        FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE SET NULL,
    ADD CONSTRAINT verification_events_agent_id_fkey
        FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL,
    ADD CONSTRAINT verification_events_mcp_server_id_fkey
        FOREIGN KEY (mcp_server_id) REFERENCES mcp_servers(id) ON DELETE SET NULL,
    ADD CONSTRAINT verification_events_check
        CHECK (agent_id IS NULL OR mcp_server_id IS NULL);

-- audit_logs: a row that loses its user or its organization.

CREATE OR REPLACE FUNCTION audit_log_clears_text_with_reference()
RETURNS TRIGGER AS $$
BEGIN
    IF (OLD.user_id IS NOT NULL AND NEW.user_id IS NULL)
       OR (OLD.organization_id IS NOT NULL AND NEW.organization_id IS NULL) THEN
        NEW.ip_address := NULL;
        NEW.user_agent := NULL;
        NEW.metadata := NULL;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_audit_log_clears_text_with_reference ON audit_logs;

CREATE TRIGGER trg_audit_log_clears_text_with_reference
    BEFORE UPDATE OF user_id, organization_id ON audit_logs
    FOR EACH ROW
    EXECUTE FUNCTION audit_log_clears_text_with_reference();

-- verification_events: a row that loses its organization.

CREATE OR REPLACE FUNCTION verification_event_clears_text_with_organization()
RETURNS TRIGGER AS $$
BEGIN
    IF OLD.organization_id IS NOT NULL AND NEW.organization_id IS NULL THEN
        NEW.agent_name := NULL;
        NEW.mcp_server_name := NULL;
        NEW.initiator_id := NULL;
        NEW.initiator_name := NULL;
        NEW.initiator_ip := NULL;
        NEW.location := NULL;
        NEW.details := NULL;
        NEW.metadata := NULL;
        NEW.error_reason := NULL;
        NEW.reason := NULL;
        NEW.execution_error := NULL;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_verification_event_clears_text_with_organization ON verification_events;

CREATE TRIGGER trg_verification_event_clears_text_with_organization
    BEFORE UPDATE OF organization_id ON verification_events
    FOR EACH ROW
    EXECUTE FUNCTION verification_event_clears_text_with_organization();

-- A deleted user: the rows that hold the user other than through a foreign key.

-- The index holds only the events a user started, the ones the trigger looks
-- up by initiator.

CREATE INDEX IF NOT EXISTS idx_verification_events_user_initiator
    ON verification_events (initiator_id)
    WHERE initiator_type = 'user';

-- A row holds the user when its text columns, read as one text without case,
-- hold the user's id or email address anywhere, or when one of them, or a text
-- value anywhere in metadata, is the user's name, whole. metadata is read as
-- JSON text, where a quote or a backslash is written with a backslash before
-- it, so an email address or a name is looked for in that form too. Each
-- inner SELECT ends in OFFSET 0 so that the one text is built once for a row.

CREATE OR REPLACE FUNCTION user_delete_clears_text_about_user()
RETURNS TRIGGER AS $$
DECLARE
    id_text    text := lower(OLD.id::text);
    email_text text := lower(NULLIF(btrim(OLD.email), ''));
    email_json text := btrim(to_jsonb(lower(NULLIF(btrim(OLD.email), '')))::text, '"');
    name_text  text := lower(NULLIF(btrim(OLD.name), ''));
    name_json  text := btrim(to_jsonb(lower(NULLIF(btrim(OLD.name), '')))::text, '"');
    name_value jsonb := jsonb_build_object('name', OLD.name);
BEGIN
    -- The events the user started.
    UPDATE verification_events v
    SET initiator_id = NULL,
        initiator_name = NULL,
        initiator_ip = NULL,
        location = NULL,
        details = NULL,
        metadata = NULL,
        error_reason = NULL,
        reason = NULL,
        execution_error = NULL
    WHERE v.initiator_type = 'user'
      AND v.initiator_id = OLD.id;

    -- When the organization is deleted with the user, its rows lose their
    -- organization in the same statement and the two triggers above clear them.
    IF NOT EXISTS (SELECT 1 FROM organizations o WHERE o.id = OLD.organization_id) THEN
        RETURN NULL;
    END IF;

    -- The events of the user's organization that someone else started and that
    -- hold the user: the ones the user approved or denied.
    UPDATE verification_events v
    SET initiator_ip = NULL,
        location = NULL,
        details = NULL,
        metadata = NULL,
        error_reason = NULL,
        reason = NULL,
        execution_error = NULL
    WHERE v.id IN (
        SELECT h.id
        FROM (SELECT e.id, e.location, e.details, e.error_reason, e.reason, e.execution_error, e.metadata,
                     lower(concat_ws(E'\n', e.location, e.details, e.error_reason, e.reason,
                                     e.execution_error, e.metadata::text)) AS held
              FROM verification_events e
              WHERE e.organization_id = OLD.organization_id
              OFFSET 0) h
        WHERE strpos(h.held, id_text) > 0
           OR strpos(h.held, email_text) > 0
           OR strpos(h.held, email_json) > 0
           OR ((strpos(h.held, name_text) > 0 OR strpos(h.held, name_json) > 0)
               AND (OLD.name IN (h.location, h.details, h.error_reason, h.reason, h.execution_error)
                    OR jsonb_path_exists(h.metadata, '$.** ? (@ == $name)', name_value))));

    -- The audit rows of the user's organization that someone else wrote and
    -- that hold the user.
    UPDATE audit_logs a
    SET ip_address = NULL,
        user_agent = NULL,
        metadata = NULL
    WHERE a.id IN (
        SELECT h.id
        FROM (SELECT l.id, l.user_agent, l.metadata,
                     lower(concat_ws(E'\n', l.user_agent, l.metadata::text)) AS held
              FROM audit_logs l
              WHERE l.organization_id = OLD.organization_id
              OFFSET 0) h
        WHERE strpos(h.held, id_text) > 0
           OR strpos(h.held, email_text) > 0
           OR strpos(h.held, email_json) > 0
           OR ((strpos(h.held, name_text) > 0 OR strpos(h.held, name_json) > 0)
               AND (OLD.name = h.user_agent
                    OR jsonb_path_exists(h.metadata, '$.** ? (@ == $name)', name_value))));

    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

-- The trigger and the function of this migration's first form, which reached
-- only the events the user started.
DROP TRIGGER IF EXISTS trg_user_delete_clears_verification_initiator ON users;
DROP FUNCTION IF EXISTS user_delete_clears_verification_initiator();

-- Triggers of one kind on one table fire in the order of their names. This one
-- is named to fire after trg_user_delete_removes_requests_and_audit_copies
-- (migration 137), so the rows that trigger handles have lost user_email and
-- user_name, and keep the rest of their metadata, before this one reads them.
DROP TRIGGER IF EXISTS trg_user_delete_text_about_user_is_cleared ON users;

CREATE TRIGGER trg_user_delete_text_about_user_is_cleared
    AFTER DELETE ON users
    FOR EACH ROW
    EXECUTE FUNCTION user_delete_clears_text_about_user();
