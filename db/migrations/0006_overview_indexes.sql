-- covering indexes for the per-playlist aggregates of the overview and the cache page
CREATE INDEX idx_videos_stats ON videos (playlist_id, missing_since, size, mtime, id);
CREATE INDEX idx_cache_size ON cache_entries (size) WHERE path IS NOT NULL;
CREATE INDEX idx_cache_cover ON cache_entries (video_id, kind, variant, source_size, source_mtime, path);
