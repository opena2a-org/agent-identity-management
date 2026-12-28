-- Migration 154: audit log rows and verification event rows stay when the user,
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
-- can outlive its agent or its MCP server. A trigger on INSERT still refuses a
-- new event that names neither, as the check did.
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
--     resource_type, resource_id, location, details, metadata, error_reason,
--     reason and execution_error become NULL. resource_type holds the resource
--     as the agent wrote it.
--
--   verification_events, when a user is deleted (initiator_id has no foreign
--   key, so a trigger on users finds the rows whose initiator_type is 'user'
--   and whose initiator_id is the user):
--     initiator_id, initiator_name, initiator_ip, resource_type, resource_id,
--     location, details, metadata, error_reason, reason and execution_error
--     become NULL. agent_name and mcp_server_name stay unless they hold the
--     user: the agent or the server is still the organization's.
--
--   verification_events and audit_logs, when a user is deleted, for the rows of
--   the user's organization that hold the user with no reference to the user.
--   An event an agent started and the user approved or denied holds the user's
--   id and name and the reason the user typed. A resource an agent names, or an
--   audit row another user wrote, can hold the user's email address. The same
--   trigger on users reads the organization's rows:
--     A row whose text holds the user's id refers to the user. An event loses
--     initiator_ip, resource_type, resource_id, location, details, metadata,
--     error_reason, reason and execution_error; an audit row loses ip_address,
--     user_agent and metadata.
--     A row whose text holds the user's whole email address and not the id
--     loses the columns the address stands in, and no other column for it.
--     The user's name is looked for only in the rows above, in the events the
--     user started and in the audit rows whose resource_id is the user. A
--     column that holds it there becomes NULL. A name alone, in any other row,
--     can be another person's, and that row is left as it is.
--     initiator_id and user_id stay, as they are the agent's or another user's.
--   An audit row about the user that an administrator wrote (resource_id is
--   the user) keeps resource_id and the rest of its metadata once migration
--   137's trigger has taken user_email and user_name out of it, as before.
--   This read is of every audit row and verification event of the user's
--   organization, once for each deleted user; it is skipped when the
--   organization is deleted in the same statement.
--
--   action says what happened and stays, with one exception: an agent's request
--   writes the capability it names there. In a row that refers to the user, or
--   that loses its organization, an action that is not one word of letters,
--   digits and _ . : * / - is cleared, and in any row of the user's
--   organization one that holds the user's id or whole email address is.
--   verification_events.action becomes NULL; audit_logs.action is NOT NULL and
--   becomes 'removed'.
--
-- Every row keeps its id, what happened (action as above, and for an audit row
-- its resource type and id, for a verification its protocol, type, status,
-- result, error code, scores and drift lists), when it happened, and the ids of
-- the agent, MCP server and organization that still exist.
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
-- migrations/down/154_audit_rows_stay_when_a_user_or_organization_is_deleted.sql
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

-- A new event names an agent or an MCP server. A row that is written with
-- neither is refused with the error the check gave; a row that had one and
-- outlived it is an UPDATE, which this does not reach.

CREATE OR REPLACE FUNCTION verification_event_needs_a_target()
RETURNS TRIGGER AS $$
BEGIN
    IF NEW.agent_id IS NULL AND NEW.mcp_server_id IS NULL THEN
        RAISE EXCEPTION 'new row for relation "verification_events" names neither an agent nor an MCP server'
            USING ERRCODE = 'check_violation',
                  TABLE = 'verification_events',
                  CONSTRAINT = 'verification_events_check';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_verification_event_needs_a_target ON verification_events;

CREATE TRIGGER trg_verification_event_needs_a_target
    BEFORE INSERT ON verification_events
    FOR EACH ROW
    EXECUTE FUNCTION verification_event_needs_a_target();

-- An action that is one plain word, as 'update' or 'file:read' is. Any other
-- can be free text: it can hold an email address or a full name.

CREATE OR REPLACE FUNCTION audit_action_is_plain(action text)
RETURNS boolean AS $$
    SELECT action ~ '^[A-Za-z0-9_.:*/-]*$';
$$ LANGUAGE sql IMMUTABLE;

-- audit_logs: a row that loses its user or its organization.

CREATE OR REPLACE FUNCTION audit_log_clears_text_with_reference()
RETURNS TRIGGER AS $$
BEGIN
    IF (OLD.user_id IS NOT NULL AND NEW.user_id IS NULL)
       OR (OLD.organization_id IS NOT NULL AND NEW.organization_id IS NULL) THEN
        NEW.ip_address := NULL;
        NEW.user_agent := NULL;
        NEW.metadata := NULL;
        IF NOT audit_action_is_plain(NEW.action) THEN
            NEW.action := 'removed';
        END IF;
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
        NEW.resource_type := NULL;
        NEW.resource_id := NULL;
        NEW.location := NULL;
        NEW.details := NULL;
        NEW.metadata := NULL;
        NEW.error_reason := NULL;
        NEW.reason := NULL;
        NEW.execution_error := NULL;
        IF NOT audit_action_is_plain(NEW.action) THEN
            NEW.action := NULL;
        END IF;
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

-- A value as the text the user is looked for in: without case, with each JSON
-- escape as a space, and with %40 and %2B, which a URL writes for @ and +, as
-- those characters. A plain column is given as a JSON string, so one rule reads
-- both.

CREATE OR REPLACE FUNCTION deleted_user_search_text(value jsonb)
RETURNS text AS $$
    SELECT replace(replace(
        regexp_replace(lower(value::text), '\\(u[0-9a-f]{4}|[bfnrt"\\/])', ' ', 'g'),
        '%40', '@'), '%2b', '+');
$$ LANGUAGE sql IMMUTABLE;

-- A text as a regular expression that matches it and nothing else.

CREATE OR REPLACE FUNCTION deleted_user_search_literal(value text)
RETURNS text AS $$
    SELECT regexp_replace(
        substr(t, 2, length(t) - 2), '([^[:alnum:][:space:]])', '\\\1', 'g')
    FROM (SELECT deleted_user_search_text(to_jsonb(NULLIF(btrim(value), ''))) AS t) x;
$$ LANGUAGE sql IMMUTABLE;

-- The keys of texts whose value holds the user: the id or the whole address in
-- any of them and, when the row refers to the user or one of them holds the id
-- or the address, the name in those not listed in not_by_name.

CREATE OR REPLACE FUNCTION deleted_user_held_in(
    texts jsonb, id_text text, address_pattern text, name_pattern text,
    refers boolean, not_by_name text[])
RETURNS text[] AS $$
DECLARE
    held text[];
BEGIN
    SELECT COALESCE(array_agg(t.key), '{}') INTO held
    FROM jsonb_each(texts) t, LATERAL deleted_user_search_text(t.value) s(txt)
    WHERE strpos(s.txt, id_text) > 0 OR s.txt ~ address_pattern;

    IF refers OR cardinality(held) > 0 THEN
        SELECT held || COALESCE(array_agg(t.key), '{}') INTO held
        FROM jsonb_each(texts) t
        WHERE t.key <> ALL (held || not_by_name)
          AND deleted_user_search_text(t.value) ~ name_pattern;
    END IF;
    RETURN held;
END;
$$ LANGUAGE plpgsql IMMUTABLE;

-- An address stands whole when it is not part of a longer one. Before it stands
-- the start, a character no address holds, or a %XX of a URL; a dot, a quote,
-- an ampersand, a percent sign or a hyphen between that and the address is
-- punctuation, while one after a letter or a digit belongs to a longer address,
-- as in o'brien@. After it stands no letter or digit, and no dot or hyphen that
-- a letter or a digit follows.
--
-- The rows are first narrowed with a plain text search, and the patterns run on
-- the rows it finds. Each inner SELECT that ends in OFFSET 0 builds that text
-- once for a row.

CREATE OR REPLACE FUNCTION user_delete_clears_text_about_user()
RETURNS TRIGGER AS $$
DECLARE
    id_text         text := lower(OLD.id::text);
    email_text      text := lower(NULLIF(btrim(OLD.email), ''));
    email_json      text := btrim(to_jsonb(lower(NULLIF(btrim(OLD.email), '')))::text, '"');
    address_pattern text := '(^|[^[:alnum:]_+.''&%-]|%[0-9a-f]{2})[.''&%-]*'
                            || deleted_user_search_literal(OLD.email)
                            || '(?![[:alnum:]]|\.[[:alnum:]]|-+[[:alnum:]])';
    name_pattern    text := '(?<![[:alnum:]])' || deleted_user_search_literal(OLD.name) || '(?![[:alnum:]])';
BEGIN
    -- The events the user started.
    UPDATE verification_events v
    SET initiator_id = NULL,
        initiator_name = NULL,
        initiator_ip = NULL,
        resource_type = NULL,
        resource_id = NULL,
        location = NULL,
        details = NULL,
        metadata = NULL,
        error_reason = NULL,
        reason = NULL,
        execution_error = NULL,
        action = CASE WHEN audit_action_is_plain(v.action) AND 'action' <> ALL (c.held) THEN v.action END,
        agent_name = CASE WHEN 'agent_name' <> ALL (c.held) THEN v.agent_name END,
        mcp_server_name = CASE WHEN 'mcp_server_name' <> ALL (c.held) THEN v.mcp_server_name END
    FROM (SELECT e.id,
                 deleted_user_held_in(
                     jsonb_strip_nulls(jsonb_build_object(
                         'action', e.action, 'agent_name', e.agent_name, 'mcp_server_name', e.mcp_server_name)),
                     id_text, address_pattern, name_pattern, true, ARRAY['action']) AS held
          FROM verification_events e
          WHERE e.initiator_type = 'user'
            AND e.initiator_id = OLD.id) c
    WHERE v.id = c.id;

    -- When the organization is deleted with the user, its rows lose their
    -- organization in the same statement and the two triggers above clear them.
    IF NOT EXISTS (SELECT 1 FROM organizations o WHERE o.id = OLD.organization_id) THEN
        RETURN NULL;
    END IF;

    -- The other events of the user's organization that hold the user: the ones
    -- the user approved or denied, and the ones whose text holds the user's
    -- email address. The name of another user who started an event is not
    -- searched for this user's name, which can be the same.
    UPDATE verification_events v
    SET initiator_ip = CASE WHEN NOT c.refers THEN v.initiator_ip END,
        resource_type = CASE WHEN NOT c.refers AND 'resource_type' <> ALL (c.held) THEN v.resource_type END,
        resource_id = CASE WHEN NOT c.refers AND 'resource_id' <> ALL (c.held) THEN v.resource_id END,
        location = CASE WHEN NOT c.refers AND 'location' <> ALL (c.held) THEN v.location END,
        details = CASE WHEN NOT c.refers AND 'details' <> ALL (c.held) THEN v.details END,
        metadata = CASE WHEN NOT c.refers AND 'metadata' <> ALL (c.held) THEN v.metadata END,
        error_reason = CASE WHEN NOT c.refers AND 'error_reason' <> ALL (c.held) THEN v.error_reason END,
        reason = CASE WHEN NOT c.refers AND 'reason' <> ALL (c.held) THEN v.reason END,
        execution_error = CASE WHEN NOT c.refers AND 'execution_error' <> ALL (c.held) THEN v.execution_error END,
        action = CASE WHEN 'action' <> ALL (c.held) AND (NOT c.refers OR audit_action_is_plain(v.action)) THEN v.action END,
        initiator_name = CASE WHEN 'initiator_name' <> ALL (c.held) THEN v.initiator_name END,
        agent_name = CASE WHEN 'agent_name' <> ALL (c.held) THEN v.agent_name END,
        mcp_server_name = CASE WHEN 'mcp_server_name' <> ALL (c.held) THEN v.mcp_server_name END
    FROM (SELECT h.id, h.refers,
                 deleted_user_held_in(
                     h.texts, id_text, address_pattern, name_pattern, h.refers,
                     CASE WHEN h.initiator_type = 'user' THEN ARRAY['action', 'initiator_name']
                          ELSE ARRAY['action'] END) AS held
          FROM (SELECT t.id, t.initiator_type, strpos(t.txt, id_text) > 0 AS refers,
                       jsonb_strip_nulls(jsonb_build_object(
                           'action', t.action, 'resource_type', t.resource_type, 'resource_id', t.resource_id,
                           'location', t.location, 'details', t.details, 'error_reason', t.error_reason,
                           'reason', t.reason, 'execution_error', t.execution_error,
                           'initiator_name', t.initiator_name, 'agent_name', t.agent_name,
                           'mcp_server_name', t.mcp_server_name))
                       || jsonb_build_object('metadata', t.metadata) AS texts
                FROM (SELECT e.*,
                             lower(concat_ws(E'\n', e.action, e.resource_type, e.resource_id, e.location, e.details,
                                             e.error_reason, e.reason, e.execution_error, e.initiator_name,
                                             e.agent_name, e.mcp_server_name, e.metadata::text)) AS txt
                      FROM verification_events e
                      WHERE e.organization_id = OLD.organization_id
                      OFFSET 0) t
                WHERE strpos(t.txt, id_text) > 0
                   OR strpos(t.txt, email_text) > 0
                   OR strpos(t.txt, email_json) > 0
                   OR ((strpos(t.txt, '%40') > 0 OR strpos(t.txt, '%2b') > 0)
                       AND strpos(replace(replace(t.txt, '%40', '@'), '%2b', '+'), email_text) > 0)
                OFFSET 0) h
          OFFSET 0) c
    WHERE v.id = c.id
      AND (c.refers OR cardinality(c.held) > 0);

    -- The audit rows of the user's organization that someone else wrote and
    -- that hold the user. A row whose resource_id is the user is searched for
    -- the name too, and keeps what holds nothing of the user.
    UPDATE audit_logs a
    SET ip_address = CASE WHEN NOT c.refers THEN a.ip_address END,
        user_agent = CASE WHEN NOT c.refers AND 'user_agent' <> ALL (c.held) THEN a.user_agent END,
        metadata = CASE WHEN NOT c.refers AND 'metadata' <> ALL (c.held) THEN a.metadata END,
        action = CASE WHEN 'action' <> ALL (c.held) AND (NOT c.refers OR audit_action_is_plain(a.action))
                      THEN a.action ELSE 'removed' END
    FROM (SELECT h.id, h.refers,
                 deleted_user_held_in(
                     h.texts, id_text, address_pattern, name_pattern, h.refers OR h.about, ARRAY['action']) AS held
          FROM (SELECT t.id, strpos(t.txt, id_text) > 0 AS refers, t.resource_id = OLD.id AS about,
                       jsonb_strip_nulls(jsonb_build_object('action', t.action, 'user_agent', t.user_agent))
                       || jsonb_build_object('metadata', t.metadata) AS texts
                FROM (SELECT l.id, l.action, l.user_agent, l.metadata, l.resource_id,
                             lower(concat_ws(E'\n', l.action, l.user_agent, l.metadata::text)) AS txt
                      FROM audit_logs l
                      WHERE l.organization_id = OLD.organization_id
                      OFFSET 0) t
                WHERE t.resource_id = OLD.id
                   OR strpos(t.txt, id_text) > 0
                   OR strpos(t.txt, email_text) > 0
                   OR strpos(t.txt, email_json) > 0
                   OR ((strpos(t.txt, '%40') > 0 OR strpos(t.txt, '%2b') > 0)
                       AND strpos(replace(replace(t.txt, '%40', '@'), '%2b', '+'), email_text) > 0)
                OFFSET 0) h
          OFFSET 0) c
    WHERE a.id = c.id
      AND (c.refers OR cardinality(c.held) > 0);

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
