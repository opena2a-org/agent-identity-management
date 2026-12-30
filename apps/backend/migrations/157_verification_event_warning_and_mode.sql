-- Migration 157: a verification event says whether it was allowed with a
-- warning, and which enforcement mode its organization was in.
--
-- Two columns on verification_events:
--
--   allowed_with_warning  TRUE on an event of an action that was let through
--                         although a rule objected to it. FALSE on every row
--                         that exists when this migration runs.
--   enforcement_mode      'strict' or 'monitoring': the mode the writer of the
--                         event gave, or else the mode of the event's
--                         organization at the moment the row was inserted.
--                         NULL on every row that exists when this migration
--                         runs, and on a row inserted by a statement that
--                         names no mode.
--
-- One function decides the stored value of allowed_with_warning. A trigger
-- runs it on every INSERT of a row of verification_events and on every UPDATE
-- that names status, result or allowed_with_warning, whatever statement makes
-- it: the value is kept only when the row, as that statement leaves it, has
-- the status 'success' and a result that is NULL or 'verified'. On every other
-- row it is stored FALSE. So a row that is written or left denied, failed,
-- pending, timed out or expired holds FALSE, whatever it held before and
-- whatever the statement asked for. That includes an approved event the
-- expiry later stores as expired.
--
-- An UPDATE that names none of the three columns does not run the function
-- and changes none of the three, so the row keeps the value it had. The
-- update that sets an event's agent_id to NULL when its agent is deleted is
-- such an update. No other trigger on the table writes any of the three
-- columns.
--
-- The function never sets the value to TRUE: only the writer of an event does.
-- It does not read or change enforcement_mode, and no UPDATE in the backend
-- names that column.
--
-- Rows written: none. Both columns are added with a constant default, which
-- rewrites no row.
--
-- Re-running this migration keeps the columns and their values.
--
-- Undone by a later migration that drops the trigger, the function, the check
-- and the two columns.

ALTER TABLE verification_events ADD COLUMN IF NOT EXISTS allowed_with_warning BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE verification_events ADD COLUMN IF NOT EXISTS enforcement_mode VARCHAR(20);

ALTER TABLE verification_events DROP CONSTRAINT IF EXISTS verification_events_enforcement_mode_check;
ALTER TABLE verification_events ADD CONSTRAINT verification_events_enforcement_mode_check
    CHECK (enforcement_mode IS NULL OR enforcement_mode IN ('strict', 'monitoring'));

CREATE OR REPLACE FUNCTION verification_event_warning_follows_outcome()
RETURNS TRIGGER AS $$
BEGIN
    NEW.allowed_with_warning := COALESCE(NEW.allowed_with_warning, FALSE)
        AND NEW.status = 'success'
        AND (NEW.result IS NULL OR NEW.result = 'verified');
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_verification_event_warning_follows_outcome ON verification_events;

CREATE TRIGGER trg_verification_event_warning_follows_outcome
    BEFORE INSERT OR UPDATE OF status, result, allowed_with_warning ON verification_events
    FOR EACH ROW
    EXECUTE FUNCTION verification_event_warning_follows_outcome();
