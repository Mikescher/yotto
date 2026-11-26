package models

import "time"

// PlaylistOrder is the order module of a playlist: whether and under which file name its order is exported to the
// central order repository.
type PlaylistOrder struct {
	PlaylistID PlaylistID `db:"playlist_id"`
	Enabled    bool       `db:"enabled"`
	Filename   string     `db:"filename"`
	// ChangedAt is bumped whenever the entries change; the file is up to date when SyncedAt >= ChangedAt.
	ChangedAt    *time.Time `db:"changed_at"`
	SyncedAt     *time.Time `db:"synced_at"`
	LastCommitAt *time.Time `db:"last_commit_at"`
	LastCommit   *string    `db:"last_commit"`
	LastError    *string    `db:"last_error"`
	UpdatedAt    time.Time  `db:"updated_at"`
	// byte-level shape of the imported file (ordersync.Format)
	SrcBOM      bool   `db:"src_bom"`
	SrcEOL      string `db:"src_eol"`
	SrcFinalEOL bool   `db:"src_final_eol"`
}

func (o PlaylistOrder) Pending() bool {
	return o.ChangedAt != nil && (o.SyncedAt == nil || o.SyncedAt.Before(*o.ChangedAt))
}

// OrderEntry is one line of an order file. Kind decides which fields are used: entries carry extractor, id,
// date and comment; comment and error lines only Raw.
type OrderEntry struct {
	PlaylistID PlaylistID    `db:"playlist_id"`
	Line       int           `db:"line"`
	Kind       OrderLineKind `db:"kind"`
	Extractor  string        `db:"extractor"`
	EntryID    string        `db:"entry_id"`
	Date       string        `db:"date"`
	Comment    string        `db:"comment"`
	// Raw is the line as imported; nil for entries yotto added, which makes the writer re-pad the whole file.
	Raw     *string    `db:"raw"`
	AddedAt *time.Time `db:"added_at"`
}
