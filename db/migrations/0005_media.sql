-- ffprobe result per video; stale once size/mtime of the video differ from source_size/source_mtime
CREATE TABLE video_probes
(
    video_id     TEXT    NOT NULL PRIMARY KEY REFERENCES videos (id) ON DELETE CASCADE,
    source_size  INTEGER NOT NULL,
    source_mtime INTEGER NOT NULL,
    -- seconds
    duration     REAL    NULL,
    -- ffprobe format_name, e.g. 'matroska,webm'
    container    TEXT    NULL,
    vcodec       TEXT    NULL,
    acodec       TEXT    NULL,
    width        INTEGER NULL,
    height       INTEGER NULL,
    fps          REAL    NULL,
    -- bits per second
    bitrate      INTEGER NULL,
    -- set when ffprobe failed; not retried until the file changes
    error        TEXT    NULL,
    probed_at    INTEGER NOT NULL
) STRICT;
