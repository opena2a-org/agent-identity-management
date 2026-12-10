-- Migration 146: values an extension keeps beside a record.
--
-- An extension stores a JSON value of its own beside a record of the server,
-- such as an agent, without a column in the record's table. Each row is one
-- value. Its key is the organization the record belongs to (organization_id),
-- the kind of record (record_kind, for example 'agent'), the record's id
-- (record_id) and the extension's name (namespace). Every statement that
-- reads or writes a row names all four.
--
-- record_id has no foreign key: the kind decides which table it names, and a
-- value is not removed when its record is. Deleting the organization deletes
-- its rows. No query of the server reads this table, and with no extension it
-- stays empty.
--
-- This migration only adds a table; it changes no existing row and no other
-- table. Re-running it keeps the table. A later migration that drops the table
-- undoes it.

CREATE TABLE IF NOT EXISTS extension_attachments (
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    record_kind     TEXT NOT NULL,
    record_id       UUID NOT NULL,
    namespace       TEXT NOT NULL,
    value           JSONB NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (organization_id, record_kind, record_id, namespace)
);
