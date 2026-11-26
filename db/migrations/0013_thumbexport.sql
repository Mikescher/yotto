-- thumbnail-export module of a playlist: generated thumbnails of videos without thumbnail file are written as
-- <basename>.<format> into the target, at the video's path relative to the library folder
CREATE TABLE playlist_thumbexport
(
    playlist_id     TEXT    NOT NULL PRIMARY KEY REFERENCES playlists (id) ON DELETE CASCADE,
    enabled         INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    -- NULL = target_path is an absolute folder in the container
    connection_id   TEXT    NULL REFERENCES connections (id) ON DELETE RESTRICT,
    -- WebDAV: folder below the connection's base folder
    target_path     TEXT    NOT NULL DEFAULT '',
    format          TEXT    NOT NULL DEFAULT 'png' CHECK (format IN ('png', 'jpg')),
    -- 'auto': after every media job that created thumbnails
    mode            TEXT    NOT NULL DEFAULT 'manual' CHECK (mode IN ('manual', 'auto')),
    last_run_at     INTEGER NULL,
    last_success_at INTEGER NULL,
    last_error      TEXT    NULL,
    updated_at      INTEGER NOT NULL
) STRICT;

-- a thumbnail placed in (or found in) a target; the video is no candidate for that target until its file changes,
-- also when no library scan sees the file (target outside the library)
CREATE TABLE thumbexport_items
(
    video_id     TEXT    NOT NULL PRIMARY KEY REFERENCES videos (id) ON DELETE CASCADE,
    -- PlaylistThumbExport.TargetKey: '<connection id or empty>|<target path>'
    target       TEXT    NOT NULL,
    -- relative to the target
    path         TEXT    NOT NULL,
    -- 'exists': a file of that name was there already and was left alone
    result       TEXT    NOT NULL CHECK (result IN ('exported', 'exists')),
    source_size  INTEGER NOT NULL,
    source_mtime INTEGER NOT NULL,
    created_at   INTEGER NOT NULL
) STRICT;
