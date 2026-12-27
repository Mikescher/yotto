-- foreign_keys: off
-- SQLite cannot change a CHECK, so the table is rebuilt; with foreign keys on, DROP TABLE would clear every reference.
CREATE TABLE connections_new
(
    id               TEXT    NOT NULL PRIMARY KEY,
    type             TEXT    NOT NULL CHECK (type IN ('webdav', 'scn', 'git', 'youtube', 'youtube_account', 'llm')),
    name             TEXT    NOT NULL UNIQUE,
    -- JSON object of the type's fields, secrets included; never rendered, logged or written to events
    config           TEXT    NOT NULL DEFAULT '{}',
    last_test_ok     INTEGER NULL CHECK (last_test_ok IN (0, 1)),
    last_test_result TEXT    NULL,
    last_test_at     INTEGER NULL,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
) STRICT;

INSERT INTO connections_new (id, type, name, config, last_test_ok, last_test_result, last_test_at, created_at, updated_at)
SELECT id, type, name, config, last_test_ok, last_test_result, last_test_at, created_at, updated_at
FROM connections;

DROP TABLE connections;

ALTER TABLE connections_new RENAME TO connections;

-- set = the playlist is read through this YouTube account (Watch Later, private playlists) instead of the Data API
ALTER TABLE playlist_apisync ADD COLUMN account_connection_id TEXT NULL REFERENCES connections (id) ON DELETE SET NULL;
