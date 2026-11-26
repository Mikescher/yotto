-- auto-dedup of the download module: skip re-uploads of videos that are already there
ALTER TABLE playlist_download ADD COLUMN dedup_enabled INTEGER NOT NULL DEFAULT 0 CHECK (dedup_enabled IN (0, 1));
-- comparison set: 'library' (the playlist's library), 'target' (+ libraries of the download targets and the videos
-- already in the task's archive), 'all' (all libraries)
ALTER TABLE playlist_download ADD COLUMN dedup_scope TEXT NOT NULL DEFAULT 'target' CHECK (dedup_scope IN ('library', 'target', 'all'));
-- minimum LLM confidence (0..1) to skip a video
ALTER TABLE playlist_download ADD COLUMN dedup_threshold REAL NOT NULL DEFAULT 0.8 CHECK (dedup_threshold >= 0 AND dedup_threshold <= 1);
ALTER TABLE playlist_download ADD COLUMN dedup_connection_id TEXT NULL REFERENCES connections (id) ON DELETE SET NULL;
-- only evaluate and log: archive unchanged, no notification
ALTER TABLE playlist_download ADD COLUMN dedup_dry_run INTEGER NOT NULL DEFAULT 0 CHECK (dedup_dry_run IN (0, 1));

-- one evaluated new entry of a download task: the prefilter found candidates, the LLM judged the best ones
CREATE TABLE dedup_decisions
(
    id               TEXT    NOT NULL PRIMARY KEY,
    playlist_id      TEXT    NOT NULL REFERENCES playlists (id) ON DELETE CASCADE,
    task_id          TEXT    NOT NULL REFERENCES download_tasks (id) ON DELETE CASCADE,
    -- the new entry of the YouTube playlist
    video_id         TEXT    NOT NULL,
    title            TEXT    NOT NULL,
    uploader         TEXT    NOT NULL DEFAULT '',
    -- seconds
    duration         REAL    NULL,
    -- YYYYMMDD
    upload_date      TEXT    NULL,
    -- where the entry came from: 'api' (yt_items) or 'ytdlp' (--flat-playlist)
    source           TEXT    NOT NULL CHECK (source IN ('api', 'ytdlp')),
    -- the existing video it was compared with (best candidate or the LLM's pick); videos.id when it is a library
    -- video (no foreign key: the decision outlives the file)
    match_video_id   TEXT    NULL,
    match_youtube_id TEXT    NULL,
    match_title      TEXT    NOT NULL,
    match_uploader   TEXT    NOT NULL DEFAULT '',
    match_duration   REAL    NULL,
    match_date       TEXT    NULL,
    -- library name or "Archive <task>"
    match_origin     TEXT    NOT NULL DEFAULT '',
    -- prefilter score of the match (0..1) and all candidates sent to the LLM (JSON array)
    score            REAL    NOT NULL,
    candidates       TEXT    NOT NULL DEFAULT '[]',
    llm_duplicate    INTEGER NULL CHECK (llm_duplicate IN (0, 1)),
    llm_confidence   REAL    NULL,
    llm_reason       TEXT    NULL,
    llm_model        TEXT    NULL,
    llm_error        TEXT    NULL,
    -- 'duplicate' (confidence at or above the threshold: skipped), 'keep' (downloaded), 'error' (LLM failed: downloaded)
    decision         TEXT    NOT NULL CHECK (decision IN ('duplicate', 'keep', 'error')),
    threshold        REAL    NOT NULL,
    -- evaluated only, the archive was not changed
    dry_run          INTEGER NOT NULL DEFAULT 0 CHECK (dry_run IN (0, 1)),
    -- the entry was written to the task's archive
    archived_at      INTEGER NULL,
    -- "trotzdem herunterladen": never skip this video again; restored_at = removed from the archive again
    overridden       INTEGER NOT NULL DEFAULT 0 CHECK (overridden IN (0, 1)),
    overridden_at    INTEGER NULL,
    overridden_by    TEXT    NULL,
    restored_at      INTEGER NULL,
    job_id           TEXT    NULL,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL,
    UNIQUE (task_id, video_id)
) STRICT;

CREATE INDEX idx_dedup_decisions_playlist ON dedup_decisions (playlist_id, created_at);
CREATE INDEX idx_dedup_decisions_video ON dedup_decisions (playlist_id, video_id);
