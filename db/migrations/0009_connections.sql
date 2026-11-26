CREATE TABLE connections
(
    id               TEXT    NOT NULL PRIMARY KEY,
    type             TEXT    NOT NULL CHECK (type IN ('webdav', 'scn', 'git', 'youtube', 'llm')),
    name             TEXT    NOT NULL UNIQUE,
    -- JSON object of the type's fields, secrets included; never rendered, logged or written to events
    config           TEXT    NOT NULL DEFAULT '{}',
    last_test_ok     INTEGER NULL CHECK (last_test_ok IN (0, 1)),
    last_test_result TEXT    NULL,
    last_test_at     INTEGER NULL,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
) STRICT;

-- last known result per monitored subject (job key, overdue schedule, …); a notification is sent only on a change
CREATE TABLE status_states
(
    -- 'job:<job key>', 'overdue:<schedule key>', or a module's own key
    key         TEXT    NOT NULL PRIMARY KEY,
    kind        TEXT    NOT NULL CHECK (kind IN ('job', 'overdue', 'custom')),
    label       TEXT    NOT NULL,
    playlist_id TEXT    NULL REFERENCES playlists (id) ON DELETE CASCADE,
    job_type    TEXT    NOT NULL DEFAULT '',
    failing     INTEGER NOT NULL CHECK (failing IN (0, 1)),
    error       TEXT    NULL,
    -- start of the current state
    since       INTEGER NOT NULL,
    last_at     INTEGER NOT NULL,
    last_job_id TEXT    NULL
) STRICT;

CREATE INDEX idx_status_states_failing ON status_states (failing, since);
