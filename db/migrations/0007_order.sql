CREATE TABLE playlist_order
(
    playlist_id    TEXT    NOT NULL PRIMARY KEY REFERENCES playlists (id) ON DELETE CASCADE,
    -- export the order into the order repository
    enabled        INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    -- file name in the repository root, e.g. 'Favorites.txt'
    filename       TEXT    NOT NULL DEFAULT '',
    -- last change of the entries; the repository file is current when synced_at >= changed_at
    changed_at     INTEGER NULL,
    synced_at      INTEGER NULL,
    last_commit_at INTEGER NULL,
    last_commit    TEXT    NULL,
    last_error     TEXT    NULL,
    updated_at     INTEGER NOT NULL
) STRICT;

-- one row per line of the order file, in file order
CREATE TABLE order_entries
(
    playlist_id TEXT    NOT NULL REFERENCES playlists (id) ON DELETE CASCADE,
    line        INTEGER NOT NULL,
    kind        TEXT    NOT NULL CHECK (kind IN ('entry', 'comment', 'error')),
    -- 'youtube', 'filename', 'filepath', … as written in the file (matched case-insensitively)
    extractor   TEXT    NOT NULL DEFAULT '',
    entry_id    TEXT    NOT NULL DEFAULT '',
    -- 'yyyy-MM-dd HH:mm' or ''
    date        TEXT    NOT NULL DEFAULT '',
    comment     TEXT    NOT NULL DEFAULT '',
    -- the line as imported; NULL for entries yotto appended (the writer then re-pads the file like the old viewer)
    raw         TEXT    NULL,
    added_at    INTEGER NULL,
    PRIMARY KEY (playlist_id, line)
) STRICT;
