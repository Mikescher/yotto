package db

import (
	"context"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func (d *Database) CountAccounts(ctx context.Context) (int64, error) {
	return d.queryInt(ctx, "SELECT COUNT(*) FROM accounts", sq.PP{})
}

func (d *Database) CreateAccount(ctx context.Context, a models.Account) error {
	if _, err := sq.InsertSingle(ctx, d.sq, "accounts", a); err != nil {
		return dbErr(err, "failed to insert account")
	}
	return nil
}

func (d *Database) GetAccount(ctx context.Context, id models.AccountID) (*models.Account, error) {
	a, err := sq.QuerySingleOpt[models.Account](ctx, d.sq, "SELECT * FROM accounts WHERE id = :id", sq.PP{"id": id}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query account")
	}
	return a, nil
}

func (d *Database) GetAccountByName(ctx context.Context, name string) (*models.Account, error) {
	a, err := sq.QuerySingleOpt[models.Account](ctx, d.sq, "SELECT * FROM accounts WHERE name = :n", sq.PP{"n": name}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query account")
	}
	return a, nil
}

func (d *Database) GetAccountByPassword(ctx context.Context, password string) (*models.Account, error) {
	a, err := sq.QuerySingleOpt[models.Account](ctx, d.sq, "SELECT * FROM accounts WHERE password = :pw", sq.PP{"pw": password}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query account")
	}
	return a, nil
}

func (d *Database) GetFirstAdmin(ctx context.Context) (*models.Account, error) {
	a, err := sq.QuerySingleOpt[models.Account](ctx, d.sq, "SELECT * FROM accounts WHERE role = :r ORDER BY created_at ASC LIMIT 1", sq.PP{"r": models.AccountRoleAdmin}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query account")
	}
	return a, nil
}

func (d *Database) SetAccountPassword(ctx context.Context, id models.AccountID, password string) error {
	_, err := d.exec(ctx, "UPDATE accounts SET password = :pw WHERE id = :id", sq.PP{"pw": password, "id": id})
	return err
}

func (d *Database) SetAccountLastLogin(ctx context.Context, id models.AccountID, t time.Time) error {
	_, err := d.exec(ctx, "UPDATE accounts SET last_login_at = :t WHERE id = :id", sq.PP{"t": t.UnixMilli(), "id": id})
	return err
}

// ListAccounts returns admins first, then by name.
func (d *Database) ListAccounts(ctx context.Context) ([]models.Account, error) {
	r, err := sq.QueryAll[models.Account](ctx, d.sq, "SELECT * FROM accounts ORDER BY role = 'admin' DESC, name COLLATE NOCASE, id", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to list accounts")
	}
	return r, nil
}

// ListAllAccountPlaylists maps every account with a restriction to its playlists (in playlist order).
func (d *Database) ListAllAccountPlaylists(ctx context.Context) (map[models.AccountID][]models.PlaylistID, error) {
	type row struct {
		AccountID  models.AccountID  `db:"account_id"`
		PlaylistID models.PlaylistID `db:"playlist_id"`
	}
	rows, err := sq.QueryAll[row](ctx, d.sq, `
		SELECT ap.account_id, ap.playlist_id FROM account_playlists ap JOIN playlists p ON p.id = ap.playlist_id
		ORDER BY ap.account_id, p.sort, p.id`, sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to list account playlists")
	}
	res := map[models.AccountID][]models.PlaylistID{}
	for _, r := range rows {
		res[r.AccountID] = append(res[r.AccountID], r.PlaylistID)
	}
	return res, nil
}

func (d *Database) GetAccountPlaylists(ctx context.Context, id models.AccountID) ([]models.PlaylistID, error) {
	type row struct {
		PlaylistID models.PlaylistID `db:"playlist_id"`
	}
	rows, err := sq.QueryAll[row](ctx, d.sq, "SELECT playlist_id FROM account_playlists WHERE account_id = :id", sq.PP{"id": id}, sq.SModeFast, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query account playlists")
	}
	res := make([]models.PlaylistID, len(rows))
	for i, r := range rows {
		res[i] = r.PlaylistID
	}
	return res, nil
}

func GetAccountQ(ctx context.Context, q sq.Queryable, id models.AccountID) (*models.Account, error) {
	a, err := sq.QuerySingleOpt[models.Account](ctx, q, "SELECT * FROM accounts WHERE id = :id", sq.PP{"id": id}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query account")
	}
	return a, nil
}

// AccountConflictQ names the column ("name" or "password") another account already uses, or "".
func AccountConflictQ(ctx context.Context, q sq.Queryable, self models.AccountID, name string, password string) (string, error) {
	n, err := queryIntQ(ctx, q, "SELECT COUNT(*) FROM accounts WHERE password = :pw AND id != :id", sq.PP{"pw": password, "id": self})
	if err != nil {
		return "", err
	}
	if n > 0 {
		return "password", nil
	}
	n, err = queryIntQ(ctx, q, "SELECT COUNT(*) FROM accounts WHERE name = :n AND id != :id", sq.PP{"n": name, "id": self})
	if err != nil {
		return "", err
	}
	if n > 0 {
		return "name", nil
	}
	return "", nil
}

func CountAdminsQ(ctx context.Context, q sq.Queryable) (int64, error) {
	return queryIntQ(ctx, q, "SELECT COUNT(*) FROM accounts WHERE role = :r", sq.PP{"r": models.AccountRoleAdmin})
}

func InsertAccountQ(ctx context.Context, q sq.Queryable, a models.Account) error {
	if _, err := sq.InsertSingle(ctx, q, "accounts", a); err != nil {
		return dbErr(err, "failed to insert account")
	}
	return nil
}

func UpdateAccountQ(ctx context.Context, q sq.Queryable, a models.Account) error {
	_, err := q.Exec(ctx, "UPDATE accounts SET name = :n, password = :pw, role = :r, all_playlists = :all WHERE id = :id",
		sq.PP{"n": a.Name, "pw": a.Password, "r": a.Role, "all": a.AllPlaylists, "id": a.ID})
	if err != nil {
		return dbErr(err, "failed to update account")
	}
	return nil
}

func SetAccountPlaylistsQ(ctx context.Context, q sq.Queryable, id models.AccountID, pids []models.PlaylistID) error {
	if _, err := q.Exec(ctx, "DELETE FROM account_playlists WHERE account_id = :id", sq.PP{"id": id}); err != nil {
		return dbErr(err, "failed to clear account playlists")
	}
	for _, p := range pids {
		if _, err := q.Exec(ctx, "INSERT OR IGNORE INTO account_playlists (account_id, playlist_id) VALUES (:a, :p)", sq.PP{"a": id, "p": p}); err != nil {
			return dbErr(err, "failed to insert account playlist")
		}
	}
	return nil
}

func DeleteAccountQ(ctx context.Context, q sq.Queryable, id models.AccountID) error {
	if _, err := q.Exec(ctx, "DELETE FROM accounts WHERE id = :id", sq.PP{"id": id}); err != nil {
		return dbErr(err, "failed to delete account")
	}
	return nil
}
