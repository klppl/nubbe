package database

import (
	"context"
	"database/sql"
	"time"
)

// HistoryUsage measures stored IRC payloads, excluding database overhead.
type HistoryUsage struct {
	User, Network                                  string
	Messages, Bytes, ExpiredMessages, ExpiredBytes int64
}

func (db *SqliteDB) HistoryUsage(ctx context.Context, user string, cutoff time.Time) ([]HistoryUsage, error) {
	return queryHistoryUsage(ctx, db.db, "length(CAST(m.raw AS BLOB))", user, sqliteTime{cutoff})
}

func (db *PostgresDB) HistoryUsage(ctx context.Context, user string, cutoff time.Time) ([]HistoryUsage, error) {
	return withTimeoutValue(ctx, postgresQueryTimeout, func(ctx context.Context) ([]HistoryUsage, error) {
		var before any
		if !cutoff.IsZero() {
			before = cutoff
		}
		return queryHistoryUsage(ctx, db.db, "octet_length(m.raw)", user, before)
	})
}

func queryHistoryUsage(ctx context.Context, db *sql.DB, size, user string, before any) ([]HistoryUsage, error) {
	expired := "m.time < $1"
	rows, err := db.QueryContext(ctx, `
        SELECT u.username, COALESCE(NULLIF(n.name, ''), n.addr),
               COUNT(m.id), COALESCE(SUM(`+size+`), 0),
               COALESCE(SUM(CASE WHEN `+expired+` THEN 1 ELSE 0 END), 0),
               COALESCE(SUM(CASE WHEN `+expired+` THEN `+size+` ELSE 0 END), 0)
        FROM "User" u
        JOIN "Network" n ON n."user" = u.id
        LEFT JOIN "MessageTarget" t ON t.network = n.id
        LEFT JOIN "Message" m ON m.target = t.id
        WHERE ($2 = '' OR u.username = $2)
        GROUP BY u.id, u.username, n.id, n.name, n.addr
        ORDER BY u.username, n.name, n.addr, n.id`, before, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []HistoryUsage
	for rows.Next() {
		var row HistoryUsage
		if err := rows.Scan(&row.User, &row.Network, &row.Messages, &row.Bytes, &row.ExpiredMessages, &row.ExpiredBytes); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}
