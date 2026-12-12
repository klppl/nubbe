package database

import (
	"context"
	"database/sql"
)

// Staged SASL EXTERNAL client certificates (see GetPendingNetworkCert). They
// live in their own Network columns, outside Network, because only the
// certificate rotation commands use them.

func (db *SqliteDB) GetPendingNetworkCert(ctx context.Context, networkID int64) (cert, key []byte, err error) {
	err = withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		return db.db.QueryRowContext(ctx, `SELECT sasl_external_pending_cert, sasl_external_pending_key
			FROM Network WHERE id = ?`, networkID).Scan(&cert, &key)
	})
	return cert, key, err
}

func (db *SqliteDB) StorePendingNetworkCert(ctx context.Context, networkID int64, cert, key []byte) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		res, err := db.db.ExecContext(ctx, `UPDATE Network
			SET sasl_external_pending_cert = ?, sasl_external_pending_key = ? WHERE id = ?`, cert, key, networkID)
		return checkPendingCertUpdate(res, err)
	})
}

func (db *PostgresDB) GetPendingNetworkCert(ctx context.Context, networkID int64) (cert, key []byte, err error) {
	err = withTimeout(ctx, postgresQueryTimeout, func(ctx context.Context) error {
		return db.db.QueryRowContext(ctx, `SELECT sasl_external_pending_cert, sasl_external_pending_key
			FROM "Network" WHERE id = $1`, networkID).Scan(&cert, &key)
	})
	return cert, key, err
}

func (db *PostgresDB) StorePendingNetworkCert(ctx context.Context, networkID int64, cert, key []byte) error {
	return withTimeout(ctx, postgresQueryTimeout, func(ctx context.Context) error {
		res, err := db.db.ExecContext(ctx, `UPDATE "Network"
			SET sasl_external_pending_cert = $1, sasl_external_pending_key = $2 WHERE id = $3`, cert, key, networkID)
		return checkPendingCertUpdate(res, err)
	})
}

func checkPendingCertUpdate(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
