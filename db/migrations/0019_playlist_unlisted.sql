-- 1 = left out of the playlist menu, the search and the start page; /p/<id> still works
ALTER TABLE playlists ADD COLUMN unlisted INTEGER NOT NULL DEFAULT 0 CHECK (unlisted IN (0, 1));
