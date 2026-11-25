-- every video a summary event covers, so a video's history also finds the bulk events it is part of;
-- no foreign keys, like events
CREATE TABLE event_videos
(
    video_id TEXT NOT NULL,
    event_id TEXT NOT NULL,
    PRIMARY KEY (video_id, event_id)
) STRICT, WITHOUT ROWID;
