package database

import (
	"context"
	"database/sql"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

func (db *SqliteDB) AppendAudit(ctx context.Context, entry adminapi.AuditEntry) error {
	return appendAudit(ctx, db.db, sqliteTime{entry.Time}, entry)
}

func (db *PostgresDB) AppendAudit(ctx context.Context, entry adminapi.AuditEntry) error {
	return appendAudit(ctx, db.db, entry.Time, entry)
}

func appendAudit(ctx context.Context, db *sql.DB, when any, entry adminapi.AuditEntry) error {
	_, err := db.ExecContext(ctx, `INSERT INTO AdminAudit(time, surface, actor, action, target, outcome)
        VALUES ($1, $2, $3, $4, $5, $6)`, when, entry.Surface, entry.Actor, entry.Action, entry.Target, entry.Outcome)
	return err
}

func (db *SqliteDB) ListAudit(ctx context.Context, limit int, before time.Time) ([]adminapi.AuditEntry, error) {
	return listAudit(ctx, db.db, limit, sqliteTime{before}, new(sqliteTime), func(value *sqliteTime) time.Time { return value.Time })
}

func (db *PostgresDB) ListAudit(ctx context.Context, limit int, before time.Time) ([]adminapi.AuditEntry, error) {
	return listAudit(ctx, db.db, limit, before, new(time.Time), func(value *time.Time) time.Time { return *value })
}

func listAudit[T any](ctx context.Context, db *sql.DB, limit int, before any, when *T, asTime func(*T) time.Time) ([]adminapi.AuditEntry, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, time, surface, actor, action, target, outcome
        FROM AdminAudit WHERE time >= $1 ORDER BY time DESC, id DESC LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]adminapi.AuditEntry, 0)
	for rows.Next() {
		var entry adminapi.AuditEntry
		if err := rows.Scan(&entry.ID, when, &entry.Surface, &entry.Actor, &entry.Action, &entry.Target, &entry.Outcome); err != nil {
			return nil, err
		}
		entry.Time = asTime(when)
		items = append(items, entry)
	}
	return items, rows.Err()
}

func (db *SqliteDB) PruneAudit(ctx context.Context, cutoff time.Time) error {
	return pruneAudit(ctx, db.db, sqliteTime{cutoff})
}

func (db *PostgresDB) PruneAudit(ctx context.Context, cutoff time.Time) error {
	return pruneAudit(ctx, db.db, cutoff)
}

func pruneAudit(ctx context.Context, db *sql.DB, cutoff any) error {
	_, err := db.ExecContext(ctx, `DELETE FROM AdminAudit WHERE time < $1`, cutoff)
	return err
}
