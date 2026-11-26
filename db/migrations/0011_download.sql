CREATE TABLE ytdlp_presets
(
    id          TEXT    NOT NULL PRIMARY KEY,
    name        TEXT    NOT NULL UNIQUE,
    -- yt-dlp options in config-file syntax (shell quoting, '#' comments, any line breaks)
    args        TEXT    NOT NULL DEFAULT '',
    description TEXT    NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
) STRICT;

-- download module of a playlist; its schedule lives in schedules under 'download:<playlist id>'
CREATE TABLE playlist_download
(
    playlist_id TEXT    NOT NULL PRIMARY KEY REFERENCES playlists (id) ON DELETE CASCADE,
    enabled     INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    -- SCN on channel YT-DL per downloaded video
    notify      INTEGER NOT NULL DEFAULT 1 CHECK (notify IN (0, 1)),
    dry_run     INTEGER NOT NULL DEFAULT 0 CHECK (dry_run IN (0, 1)),
    updated_at  INTEGER NOT NULL
) STRICT;

-- source is always the YouTube playlist of the playlist; NULL connections mean a path in the container
CREATE TABLE download_tasks
(
    id                    TEXT    NOT NULL PRIMARY KEY,
    playlist_id           TEXT    NOT NULL REFERENCES playlists (id) ON DELETE CASCADE,
    name                  TEXT    NOT NULL,
    enabled               INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    sort                  INTEGER NOT NULL DEFAULT 0,
    preset_id             TEXT    NOT NULL REFERENCES ytdlp_presets (id) ON DELETE RESTRICT,
    -- yt-dlp output template for a file name, e.g. '%(upload_date)s - %(title)s.%(ext)s'
    output_template       TEXT    NOT NULL,
    target_connection_id  TEXT    NULL REFERENCES connections (id) ON DELETE RESTRICT,
    -- WebDAV: folder below the connection's base folder; local: absolute folder
    target_path           TEXT    NOT NULL,
    archive_connection_id TEXT    NULL REFERENCES connections (id) ON DELETE RESTRICT,
    -- yt-dlp --download-archive file; WebDAV: below the connection's base folder; local: absolute
    archive_path          TEXT    NOT NULL,
    last_run_at           INTEGER NULL,
    last_success_at       INTEGER NULL,
    last_error            TEXT    NULL,
    created_at            INTEGER NOT NULL,
    updated_at            INTEGER NOT NULL,
    UNIQUE (playlist_id, name)
) STRICT;

CREATE INDEX idx_download_tasks_preset ON download_tasks (preset_id);
