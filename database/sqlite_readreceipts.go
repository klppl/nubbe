//go:build !nosqlite

package database

import (
	"context"
	"database/sql"
)

func (db *SqliteDB) ListReadReceipts(ctx context.Context, networkID int64) ([]ReadReceipt, error) {
	ctx, cancel := context.WithTimeout(ctx, sqliteQueryTimeout)
	defer cancel()

	rows, err := db.db.QueryContext(ctx, `
		SELECT id, target, timestamp FROM ReadReceipt WHERE network = :network`,
		sql.Named("network", networkID),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var receipts []ReadReceipt
	for rows.Next() {
		var r ReadReceipt
		var timestamp sqliteTime
		if err := rows.Scan(&r.ID, &r.Target, &timestamp); err != nil {
			return nil, err
		}
		r.Timestamp = timestamp.Time
		receipts = append(receipts, r)
	}
	return receipts, rows.Err()
}
