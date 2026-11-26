package models

import "time"

// AnonymousAccountID stands for the viewer of "Bibliothek ohne Login"; no row in accounts has it.
const AnonymousAccountID AccountID = "anonymous"

type Account struct {
	ID           AccountID   `db:"id"`
	Name         string      `db:"name"`
	Password     string      `db:"password"`
	Role         AccountRole `db:"role"`
	AllPlaylists bool        `db:"all_playlists"`
	CreatedAt    time.Time   `db:"created_at"`
	LastLoginAt  *time.Time  `db:"last_login_at"`

	// Playlists a viewer without AllPlaylists may see (account_playlists); filled by auth.Service.
	Playlists []PlaylistID `db:"-"`
}

func (a Account) IsAdmin() bool {
	return a.Role == AccountRoleAdmin
}

func (a Account) IsAnonymous() bool {
	return a.ID == AnonymousAccountID
}

// CanSee reports whether the account may browse the playlist at all; enabled flags are checked separately.
func (a Account) CanSee(pid PlaylistID) bool {
	if a.IsAdmin() || a.AllPlaylists {
		return true
	}
	for _, p := range a.Playlists {
		if p == pid {
			return true
		}
	}
	return false
}
