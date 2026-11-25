package db

import (
	"context"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func (d *Database) queryInt(ctx context.Context, sqlstr string, pp sq.PP) (int64, error) {
	return queryIntQ(ctx, d.sq, sqlstr, pp)
}

func queryIntQ(ctx context.Context, q sq.Queryable, sqlstr string, pp sq.PP) (int64, error) {
	rows, err := q.Query(ctx, sqlstr, pp)
	if err != nil {
		return 0, exerr.Wrap(err, "query failed").WithType(yotto.ErrDatabase).Build()
	}
	defer func() { _ = rows.Close() }()

	var v int64
	if rows.Next() {
		if err := rows.Scan(&v); err != nil {
			return 0, exerr.Wrap(err, "scan failed").WithType(yotto.ErrDatabase).Build()
		}
	}
	if err := rows.Err(); err != nil {
		return 0, exerr.Wrap(err, "rows failed").WithType(yotto.ErrDatabase).Build()
	}
	return v, nil
}

func (d *Database) exec(ctx context.Context, sqlstr string, pp sq.PP) (int64, error) {
	res, err := d.sq.Exec(ctx, sqlstr, pp)
	if err != nil {
		return 0, exerr.Wrap(err, "exec failed").WithType(yotto.ErrDatabase).Build()
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, exerr.Wrap(err, "rows affected failed").WithType(yotto.ErrDatabase).Build()
	}
	return n, nil
}

func dbErr(err error, msg string) error {
	return exerr.Wrap(err, msg).WithType(yotto.ErrDatabase).Build()
}
