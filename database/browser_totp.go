package database

import (
	"context"
	"database/sql"
)

type BrowserTOTP struct {
	Secret         string
	LastCounter    int64
	RecoveryHashes string
}

type BrowserTOTPStore struct {
	db *sql.DB
}

func (s BrowserTOTPStore) GetBrowserTOTP(ctx context.Context, id int64) (BrowserTOTP, error) {
	var record BrowserTOTP
	err := s.db.QueryRowContext(ctx, `SELECT secret, last_counter, recovery_hashes FROM BrowserTOTP WHERE user_id = $1`, id).
		Scan(&record.Secret, &record.LastCounter, &record.RecoveryHashes)
	return record, err
}

func (s BrowserTOTPStore) CreateBrowserTOTP(ctx context.Context, id int64, record BrowserTOTP) (bool, error) {
	return totpAffected(s.db.ExecContext(ctx, `INSERT INTO BrowserTOTP (user_id, secret, last_counter, recovery_hashes)
        VALUES ($1, $2, $3, $4) ON CONFLICT (user_id) DO NOTHING`, id, record.Secret, record.LastCounter, record.RecoveryHashes))
}

func (s BrowserTOTPStore) UpdateBrowserTOTP(ctx context.Context, id int64, old, updated BrowserTOTP) (bool, error) {
	return totpAffected(s.db.ExecContext(ctx, `UPDATE BrowserTOTP SET last_counter = $1, recovery_hashes = $2
        WHERE user_id = $3 AND secret = $4 AND last_counter = $5 AND recovery_hashes = $6`,
		updated.LastCounter, updated.RecoveryHashes, id, old.Secret, old.LastCounter, old.RecoveryHashes))
}

func (s BrowserTOTPStore) DeleteBrowserTOTP(ctx context.Context, id int64) (bool, error) {
	return totpAffected(s.db.ExecContext(ctx, `DELETE FROM BrowserTOTP WHERE user_id = $1`, id))
}

func totpAffected(result sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (db *SqliteDB) BrowserTOTP() BrowserTOTPStore   { return BrowserTOTPStore{db.db} }
func (db *PostgresDB) BrowserTOTP() BrowserTOTPStore { return BrowserTOTPStore{db.db} }
