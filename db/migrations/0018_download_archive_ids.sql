-- YouTube video ids in a task's download archive as of its last run; the library hides pending placeholders of these
-- (downloaded once, the file was deleted or moved since)
CREATE TABLE download_archive_ids
(
    task_id  TEXT NOT NULL REFERENCES download_tasks (id) ON DELETE CASCADE,
    video_id TEXT NOT NULL,
    PRIMARY KEY (task_id, video_id)
) STRICT, WITHOUT ROWID;
