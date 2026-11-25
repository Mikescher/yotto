package models

import "time"

type Account struct {
	ID           AccountID   `db:"id"`
	Name         string      `db:"name"`
	Password     string      `db:"password"`
	Role         AccountRole `db:"role"`
	AllPlaylists bool        `db:"all_playlists"`
	CreatedAt    time.Time   `db:"created_at"`
	LastLoginAt  *time.Time  `db:"last_login_at"`
}

func (a Account) IsAdmin() bool {
	return a.Role == AccountRoleAdmin
}
