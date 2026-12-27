-- 1 = notify only when videos.list no longer returns the removed video (it is gone, not just taken off the playlist)
ALTER TABLE playlist_apisync ADD COLUMN notify_verified INTEGER NOT NULL DEFAULT 0 CHECK (notify_verified IN (0, 1));

-- 1 = the video was still available on YouTube when it left the playlist; 0 = gone, or never checked
ALTER TABLE yt_items ADD COLUMN removed_available INTEGER NOT NULL DEFAULT 0 CHECK (removed_available IN (0, 1));
