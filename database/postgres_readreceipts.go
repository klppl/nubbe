package database

import (
	"context"
)

func (db *PostgresDB) ListReadReceipts(ctx context.Context, networkID int64) ([]ReadReceipt, error) {
	ctx, cancel := context.WithTimeout(ctx, postgresQueryTimeout)
	defer cancel()

	rows, err := db.db.QueryContext(ctx,
		`SELECT id, target, timestamp FROM "ReadReceipt" WHERE network = $1`,
		networkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var receipts []ReadReceipt
	for rows.Next() {
		var r ReadReceipt
		if err := rows.Scan(&r.ID, &r.Target, &r.Timestamp); err != nil {
			return nil, err
		}
		receipts = append(receipts, r)
	}
	return receipts, rows.Err()
}
