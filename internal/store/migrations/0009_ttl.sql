-- TTL policies: documents of a collection group are deleted some time after the
-- timestamp in one of their fields, as Firestore's TTL policies do.
CREATE TABLE ttl_policies (
    collection_id text COLLATE "C" PRIMARY KEY,
    field_path    text NOT NULL
);
