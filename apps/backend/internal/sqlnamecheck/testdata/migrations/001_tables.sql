-- A sample for TestReaderOnSamples. No program applies it.
CREATE TABLE IF NOT EXISTS widgets (
    id UUID PRIMARY KEY,
    name TEXT NOT NULL, -- a comment, with a comma
    price NUMERIC(10, 2) DEFAULT 0,
    "Label" TEXT,
    note TEXT DEFAULT 'a (quoted) value, with a comma',
    CONSTRAINT widgets_name_unique UNIQUE (name),
    UNIQUE (name, price),
    FOREIGN KEY (id) REFERENCES widgets (id)
);
CREATE TABLE gadgets (id INT, old_name TEXT, gone TEXT);
CREATE TABLE scraps (id INT);
CREATE TEMP TABLE working (id INT);
