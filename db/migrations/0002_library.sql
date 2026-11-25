CREATE TABLE playlists
(
    id                  TEXT    NOT NULL PRIMARY KEY,
    name                TEXT    NOT NULL,
    -- '' = no group
    group_name          TEXT    NOT NULL DEFAULT '',
    sort                INTEGER NOT NULL,
    youtube_playlist_id TEXT    NULL,
    enabled             INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL,
    UNIQUE (group_name, name)
) STRICT;

CREATE INDEX idx_playlists_sort ON playlists (sort);

CREATE TABLE playlist_library
(
    playlist_id         TEXT    NOT NULL PRIMARY KEY REFERENCES playlists (id) ON DELETE CASCADE,
    enabled             INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    path                TEXT    NOT NULL,
    default_view        TEXT    NOT NULL,
    default_sort        TEXT    NOT NULL,
    default_width       TEXT    NOT NULL,
    default_play_mode   TEXT    NOT NULL,
    title_from_filename INTEGER NOT NULL DEFAULT 0 CHECK (title_from_filename IN (0, 1)),
    -- 0 = only the folder itself
    recursion_depth     INTEGER NOT NULL DEFAULT 0,
    -- glob on the video file name, case-insensitive
    file_filter         TEXT    NOT NULL DEFAULT '*',
    pregen_thumbs       INTEGER NOT NULL DEFAULT 1 CHECK (pregen_thumbs IN (0, 1)),
    pregen_previews     INTEGER NOT NULL DEFAULT 1 CHECK (pregen_previews IN (0, 1)),
    pregen_transcodes   INTEGER NOT NULL DEFAULT 0 CHECK (pregen_transcodes IN (0, 1)),
    last_scan_at        INTEGER NULL,
    last_scan_ms        INTEGER NULL,
    last_scan_error     TEXT    NULL,
    updated_at          INTEGER NOT NULL
) STRICT;

CREATE TABLE videos
(
    id             TEXT    NOT NULL PRIMARY KEY,
    playlist_id    TEXT    NOT NULL REFERENCES playlists (id) ON DELETE CASCADE,
    -- relative to playlist_library.path, '/'-separated
    rel_path       TEXT    NOT NULL,
    size           INTEGER NOT NULL,
    mtime          INTEGER NOT NULL,
    -- fingerprint over size/mtime of the video and all sidecars; unchanged = no re-parse
    scan_sig       TEXT    NOT NULL,

    extractor      TEXT    NULL,
    extractor_id   TEXT    NULL,
    -- extractor_id when the extractor is YouTube; joins with the API sync
    youtube_id     TEXT    NULL,

    title          TEXT    NOT NULL,
    description    TEXT    NULL,
    -- YYYYMMDD as in info.json
    upload_date    TEXT    NULL,
    duration       REAL    NULL,
    uploader       TEXT    NULL,
    uploader_url   TEXT    NULL,
    webpage_url    TEXT    NULL,
    view_count     INTEGER NULL,
    like_count     INTEGER NULL,
    dislike_count  INTEGER NULL,
    width          INTEGER NULL,
    height         INTEGER NULL,
    fps            REAL    NULL,
    vcodec         TEXT    NULL,
    acodec         TEXT    NULL,
    -- JSON arrays
    categories     TEXT    NULL,
    tags           TEXT    NULL,

    -- sidecars, relative like rel_path
    info_json_path TEXT    NULL,
    info_toml_path TEXT    NULL,
    desc_path      TEXT    NULL,
    thumb_path     TEXT    NULL,
    -- JSON object lang -> path
    subtitles      TEXT    NULL,
    -- sha256 of the info.json bytes
    info_hash      TEXT    NULL,
    sidecar_error  TEXT    NULL,

    first_seen_at  INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL,
    missing_since  INTEGER NULL,
    UNIQUE (playlist_id, rel_path)
) STRICT;

CREATE INDEX idx_videos_youtube ON videos (youtube_id);
CREATE INDEX idx_videos_extractor ON videos (extractor_id);
