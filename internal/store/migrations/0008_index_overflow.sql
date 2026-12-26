-- Documents an index cannot hold: Postgres limits an index row to about 2.7 kB,
-- and an entry carries the indexed values and the document name. A query must not
-- miss such a document, so an index with a row here is not used until the
-- document is gone or its values are shorter.
CREATE TABLE IF NOT EXISTS index_overflow (
    index_id bigint NOT NULL,
    doc_name text   NOT NULL COLLATE "C",
    PRIMARY KEY (index_id, doc_name)
);
CREATE INDEX IF NOT EXISTS index_overflow_doc_idx ON index_overflow USING hash (doc_name);
