-- playlists a viewer without all_playlists may see; admins always see everything
CREATE TABLE account_playlists
(
    account_id  TEXT NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    playlist_id TEXT NOT NULL REFERENCES playlists (id) ON DELETE CASCADE,
    PRIMARY KEY (account_id, playlist_id)
) STRICT;

CREATE INDEX idx_account_playlists_playlist ON account_playlists (playlist_id);
