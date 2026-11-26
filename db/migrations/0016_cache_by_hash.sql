-- SHA-256 (hex) of the video file; set only while size/mtime equal file_hash_size/file_hash_mtime, i.e. the
-- scanner clears it when the file changes
ALTER TABLE videos ADD COLUMN file_hash TEXT NULL;
ALTER TABLE videos ADD COLUMN file_hash_size INTEGER NULL;
ALTER TABLE videos ADD COLUMN file_hash_mtime INTEGER NULL;

CREATE INDEX idx_videos_file_hash ON videos (file_hash, missing_since) WHERE file_hash IS NOT NULL;

-- a library existed before: the media service queues one reconcile at the next start, which removes the files of
-- the old layout
INSERT INTO settings (key, value, updated_at)
SELECT 'cache.old_layout_cleanup', '1', CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
WHERE EXISTS (SELECT 1 FROM videos)
ON CONFLICT (key) DO NOTHING;

-- cache files belong to file contents, not to video rows: two videos with the same hash share them. The old
-- entries (named after video IDs) are dropped, not converted; the reconcile job deletes their files.
DROP TABLE cache_entries;

CREATE TABLE cache_entries
(
    -- videos.file_hash; no foreign key: entries without a video row are orphans for the cleanup jobs
    hash           TEXT    NOT NULL,
    kind           TEXT    NOT NULL CHECK (kind IN ('thumb', 'preview', 'transcode')),
    -- thumb: 's'/'m', preview: '', transcode: profile name
    variant        TEXT    NOT NULL DEFAULT '',
    -- relative to the cache dir, e.g. 'thumb/ab/<hash>-s.webp'; NULL when generation failed
    path           TEXT    NULL,
    size           INTEGER NOT NULL DEFAULT 0,
    -- JSON, e.g. preview frames/grid/timestamps, transcode codecs
    meta           TEXT    NULL,
    error          TEXT    NULL,
    created_at     INTEGER NOT NULL,
    -- LRU for the transcode cache
    last_access_at INTEGER NULL,
    PRIMARY KEY (hash, kind, variant)
) STRICT;

CREATE INDEX idx_cache_kind ON cache_entries (kind, last_access_at);
CREATE INDEX idx_cache_size ON cache_entries (size) WHERE path IS NOT NULL;
