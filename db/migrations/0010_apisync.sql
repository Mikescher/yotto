CREATE TABLE playlist_apisync
(
    playlist_id       TEXT    NOT NULL PRIMARY KEY REFERENCES playlists (id) ON DELETE CASCADE,
    enabled           INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    connection_id     TEXT    NULL REFERENCES connections (id) ON DELETE SET NULL,
    -- YouTube lists new videos at the top: the playlist order is the reversed API position
    reverse_order     INTEGER NOT NULL DEFAULT 0 CHECK (reverse_order IN (0, 1)),
    -- SCN on channel YT-TVC for videos really removed
    notify            INTEGER NOT NULL DEFAULT 1 CHECK (notify IN (0, 1)),
    dry_run           INTEGER NOT NULL DEFAULT 0 CHECK (dry_run IN (0, 1)),
    tvc_enabled       INTEGER NOT NULL DEFAULT 0 CHECK (tvc_enabled IN (0, 1)),
    tvc_connection_id TEXT    NULL REFERENCES connections (id) ON DELETE SET NULL,
    -- below the base folder of the WebDAV connection, e.g. 'Backup/TVC/yt_favorites.json'
    tvc_folder        TEXT    NOT NULL DEFAULT '',
    last_sync_at      INTEGER NULL,
    last_success_at   INTEGER NULL,
    last_error        TEXT    NULL,
    -- last sync that found a difference to the stored state
    last_change_at    INTEGER NULL,
    tvc_last_file     TEXT    NULL,
    tvc_last_at       INTEGER NULL,
    updated_at        INTEGER NOT NULL
) STRICT;

-- the playlist as the YouTube Data API lists it, including videos removed since (removed_at)
CREATE TABLE yt_items
(
    playlist_id       TEXT    NOT NULL REFERENCES playlists (id) ON DELETE CASCADE,
    video_id          TEXT    NOT NULL,
    -- 0-based position at the last sighting (first occurrence); kept after removal
    position          INTEGER NOT NULL,
    -- distance from the end of the list at the last sighting: stable sort key of playlists that grow at the top
    position_rev      INTEGER NOT NULL,
    -- JSON array of further positions when the playlist holds the video more than once, else NULL
    extra_positions   TEXT    NULL,
    -- as the API returns it, "Deleted video"/"Private video" included
    title             TEXT    NOT NULL,
    channel_id        TEXT    NOT NULL DEFAULT '',
    channel_title     TEXT    NOT NULL DEFAULT '',
    privacy_status    TEXT    NOT NULL DEFAULT '',
    duration_ms       INTEGER NULL,
    published_at      INTEGER NULL,
    -- when the video was added to the playlist (snippet.publishedAt)
    added_at          INTEGER NULL,
    -- videos.list was asked for this video (deleted and private ones never answer)
    details_at        INTEGER NULL,
    source            TEXT    NOT NULL CHECK (source IN ('api', 'import')),
    first_seen        INTEGER NOT NULL,
    last_seen         INTEGER NOT NULL,
    removed_at        INTEGER NULL,
    unavailable_since INTEGER NULL,
    PRIMARY KEY (playlist_id, video_id)
) STRICT;

CREATE INDEX idx_yt_items_video ON yt_items (video_id);

-- every title a playlist entry had; the current one is the row with the latest seen_from
CREATE TABLE yt_item_titles
(
    playlist_id TEXT    NOT NULL,
    video_id    TEXT    NOT NULL,
    title       TEXT    NOT NULL,
    seen_from   INTEGER NOT NULL,
    -- last sighting with this title
    seen_to     INTEGER NOT NULL,
    source      TEXT    NOT NULL CHECK (source IN ('api', 'import')),
    PRIMARY KEY (playlist_id, video_id, seen_from),
    FOREIGN KEY (playlist_id, video_id) REFERENCES yt_items (playlist_id, video_id) ON DELETE CASCADE
) STRICT;

-- YouTube Data API units spent per connection and day
CREATE TABLE api_quota
(
    connection_id TEXT    NOT NULL,
    -- 'YYYY-MM-DD' in Pacific time, when YouTube resets the quota
    day           TEXT    NOT NULL,
    units         INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (connection_id, day)
) STRICT;
