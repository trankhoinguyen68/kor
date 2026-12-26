-- Transaction ids belong to one Postgres cluster. A dump restored into another
-- one brings changelog rows whose xid the new cluster has not reached yet: they
-- would surface as new events, one by one, as its counter catches up, while a
-- consumer resuming from an old cursor would see nothing until then.
--
-- So the feed's xid is the transaction id plus an offset. Store.Open raises the
-- offset past everything the feed has ever used when it finds the database in a
-- cluster other than the one recorded here.
--
-- IF NOT EXISTS / ON CONFLICT: restoring a dump from before this migration over
-- a newer database leaves this table behind.
CREATE TABLE IF NOT EXISTS feed_epoch (
    one               boolean PRIMARY KEY DEFAULT true CHECK (one),
    xid_offset        bigint NOT NULL DEFAULT 0,
    system_identifier text   -- NULL until recorded
);
INSERT INTO feed_epoch DEFAULT VALUES ON CONFLICT DO NOTHING;
