package views

import (
	"strconv"
	"time"

	"yotto/models"
)

type AdminAccessData struct {
	Rows      []AccessRow
	Selected  *AccountForm
	Playlists []models.Playlist
	Anonymous AnonymousForm
	Flash     string
}

type AccessRow struct {
	models.Account
	// PlaylistNames of a restricted viewer, in playlist order
	PlaylistNames []string
	Selected      bool
	Self          bool
}

func (r AccessRow) href() string {
	return "/admin/access/" + string(r.ID) + "#detail"
}

// AccountForm is the detail form of one account (ID empty = new).
type AccountForm struct {
	ID           models.AccountID
	Name         string
	Password     string
	Role         models.AccountRole
	AllPlaylists bool
	Playlists    map[models.PlaylistID]bool
	CreatedAt    *time.Time
	LastLoginAt  *time.Time
	Sessions     int64
	Self         bool
	Error        string
}

func (f AccountForm) IsNew() bool {
	return f.ID == ""
}

func (f AccountForm) Title() string {
	if f.IsNew() {
		return "Neuer Zugang"
	}
	return f.Name
}

func (f AccountForm) action() string {
	if f.IsNew() {
		return "/admin/access"
	}
	return "/admin/access/" + string(f.ID)
}

func (f AccountForm) path(sub string) string {
	return "/admin/access/" + string(f.ID) + "/" + sub
}

type AnonymousForm struct {
	Enabled      bool
	AllPlaylists bool
	Playlists    map[models.PlaylistID]bool
	Error        string
}

func roleChip(r models.AccountRole) (string, string) {
	if r == models.AccountRoleAdmin {
		return "Admin", "chip bad"
	}
	return "Ansehen", "chip"
}

func deleteAccountTitle(f AccountForm) string {
	if f.Self {
		return "Den eigenen Zugang kann nur ein anderer Admin löschen"
	}
	return "Zugang löschen"
}

func accessCount(n int) string {
	if n == 1 {
		return "1 Zugang"
	}
	return strconv.Itoa(n) + " Zugänge"
}

func sessionCount(n int64) string {
	if n == 1 {
		return "1 aktive Sitzung"
	}
	return strconv.FormatInt(n, 10) + " aktive Sitzungen"
}
