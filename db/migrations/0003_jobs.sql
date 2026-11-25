-- no foreign keys: the job history must outlive deleted playlists, videos and accounts
CREATE TABLE jobs
(
    id            TEXT    NOT NULL PRIMARY KEY,
    -- human-readable running number shown in the UI
    num           INTEGER NOT NULL UNIQUE,
    type          TEXT    NOT NULL,
    -- dedupe: at most one queued job per key, jobs with the same key never run at the same time
    key           TEXT    NULL,
    state         TEXT    NOT NULL CHECK (state IN ('queued', 'running', 'ok', 'failed', 'cancelled')),
    -- higher runs first
    priority      INTEGER NOT NULL DEFAULT 0,
    trigger       TEXT    NOT NULL CHECK (trigger IN ('manual', 'schedule', 'startup', 'system')),
    title         TEXT    NOT NULL,
    -- JSON, decoded into the typed params of the job type
    params        TEXT    NOT NULL DEFAULT '{}',
    playlist_id   TEXT    NULL,
    video_id      TEXT    NULL,
    account_id    TEXT    NULL,
    parent_id     TEXT    NULL,
    retry_of      TEXT    NULL,
    schedule_key  TEXT    NULL,
    -- 0..1, NULL = unknown
    progress      REAL    NULL,
    progress_text TEXT    NULL,
    result        TEXT    NULL,
    error         TEXT    NULL,
    created_at    INTEGER NOT NULL,
    started_at    INTEGER NULL,
    finished_at   INTEGER NULL
) STRICT;

CREATE UNIQUE INDEX idx_jobs_key_queued ON jobs (key) WHERE state = 'queued' AND key IS NOT NULL;
CREATE INDEX idx_jobs_dispatch ON jobs (state, type, priority DESC, created_at);
CREATE INDEX idx_jobs_created ON jobs (created_at);
CREATE INDEX idx_jobs_type_created ON jobs (type, created_at);
CREATE INDEX idx_jobs_key_finished ON jobs (key, finished_at);

CREATE TABLE schedules
(
    -- e.g. 'library.scan_all', later 'download:<playlist id>'
    key             TEXT    NOT NULL PRIMARY KEY,
    job_type        TEXT    NOT NULL,
    params          TEXT    NOT NULL DEFAULT '{}',
    -- module schedules disappear with their playlist
    playlist_id     TEXT    NULL REFERENCES playlists (id) ON DELETE CASCADE,
    -- robfig/cron standard syntax: 5 fields or a descriptor (@daily, @every 6h)
    cron            TEXT    NOT NULL,
    enabled         INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    next_run_at     INTEGER NULL,
    last_run_at     INTEGER NULL,
    last_success_at INTEGER NULL,
    last_job_id     TEXT    NULL,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
) STRICT;

CREATE TABLE cache_entries
(
    video_id       TEXT    NOT NULL REFERENCES videos (id) ON DELETE CASCADE,
    kind           TEXT    NOT NULL CHECK (kind IN ('thumb', 'preview', 'transcode')),
    -- thumb: 's'/'m', preview: '', transcode: profile name
    variant        TEXT    NOT NULL DEFAULT '',
    -- relative to the cache dir, e.g. 'thumb/ab/VID…-s.webp'; NULL when generation failed
    path           TEXT    NULL,
    size           INTEGER NOT NULL DEFAULT 0,
    -- JSON, e.g. preview frames/grid/timestamps, transcode codecs
    meta           TEXT    NULL,
    -- size/mtime of the source video when generated; a change invalidates the entry
    source_size    INTEGER NOT NULL,
    source_mtime   INTEGER NOT NULL,
    error          TEXT    NULL,
    created_at     INTEGER NOT NULL,
    -- LRU for the transcode cache
    last_access_at INTEGER NULL,
    PRIMARY KEY (video_id, kind, variant)
) STRICT;

CREATE INDEX idx_cache_kind ON cache_entries (kind, last_access_at);

-- replaced by the schedule 'library.scan_all'
DELETE FROM settings WHERE key = 'library_scan_interval';
