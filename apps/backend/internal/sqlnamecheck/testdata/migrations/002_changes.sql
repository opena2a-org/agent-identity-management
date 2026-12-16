-- A sample for TestReaderOnSamples. No program applies it.
ALTER TABLE widgets
    ADD COLUMN IF NOT EXISTS colour TEXT,
    ADD size INT,
    ADD CONSTRAINT widgets_size_check CHECK (size > 0),
    DROP COLUMN IF EXISTS note;
ALTER TABLE gadgets RENAME COLUMN old_name TO new_name;
ALTER TABLE gadgets DROP gone;
ALTER TABLE gadgets RENAME TO gizmos;
ALTER TABLE gizmos ADD COLUMN weight INT;
DROP TABLE IF EXISTS scraps;
CREATE TABLE IF NOT EXISTS widgets (only_this INT);
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = 'widgets') THEN
        ALTER TABLE widgets ADD COLUMN in_block BOOLEAN;
    END IF;
END $$;
-- ALTER TABLE widgets ADD COLUMN commented_out INT;
