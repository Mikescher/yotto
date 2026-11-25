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
