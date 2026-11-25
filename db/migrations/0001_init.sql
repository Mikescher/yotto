CREATE TABLE settings
(
    key        TEXT    NOT NULL PRIMARY KEY,
    value      TEXT    NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE accounts
(
    id            TEXT    NOT NULL PRIMARY KEY,
    name          TEXT    NOT NULL UNIQUE,
    -- plaintext by design (PLAN §3 Auth); login is password-only, so it must be unique
    password      TEXT    NOT NULL UNIQUE,
    role          TEXT    NOT NULL CHECK (role IN ('admin', 'viewer')),
    all_playlists INTEGER NOT NULL DEFAULT 1 CHECK (all_playlists IN (0, 1)),
    created_at    INTEGER NOT NULL,
    last_login_at INTEGER NULL
) STRICT;

CREATE TABLE sessions
(
    token_hash   TEXT    NOT NULL PRIMARY KEY,
    account_id   TEXT    NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    user_agent   TEXT    NOT NULL DEFAULT '',
    ip           TEXT    NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX idx_sessions_account ON sessions (account_id);
CREATE INDEX idx_sessions_expires ON sessions (expires_at);

-- no foreign keys: the change log must outlive deleted playlists, videos, jobs and accounts
CREATE TABLE events
(
    id          TEXT    NOT NULL PRIMARY KEY,
    type        TEXT    NOT NULL,
    playlist_id TEXT    NULL,
    video_id    TEXT    NULL,
    job_id      TEXT    NULL,
    account_id  TEXT    NULL,
    text        TEXT    NOT NULL,
    details     TEXT    NULL,
    created_at  INTEGER NOT NULL
) STRICT;

CREATE INDEX idx_events_created ON events (created_at);
CREATE INDEX idx_events_type ON events (type, created_at);
CREATE INDEX idx_events_playlist ON events (playlist_id, created_at);
CREATE INDEX idx_events_video ON events (video_id, created_at);
