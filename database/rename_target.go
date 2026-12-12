package database

import (
	"context"
	"database/sql"
	"errors"
)

// renameTargetQueries holds the statements of RenameMessageTarget for one
// SQL dialect. Each takes (network, old, new) in that order.
type renameTargetQueries struct {
	findTarget     string // (network, name) -> id
	renameTarget   string // (new, id)
	moveMessages   string // (newID, oldID)
	deleteTarget   string // (id)
	renameReceipts []string
	deleteReceipts []string // (network, old)
}

func renameMessageTarget(ctx context.Context, db *sql.DB, q *renameTargetQueries, networkID int64, oldName, newName string) error {
	if oldName == newName {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	find := func(name string) (int64, error) {
		var id int64
		err := tx.QueryRowContext(ctx, q.findTarget, networkID, name).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return id, err
	}
	oldID, err := find(oldName)
	if err != nil {
		return err
	}
	newID, err := find(newName)
	if err != nil {
		return err
	}
	switch {
	case oldID == 0:
	case newID == 0:
		if _, err := tx.ExecContext(ctx, q.renameTarget, newName, oldID); err != nil {
			return err
		}
	default:
		if _, err := tx.ExecContext(ctx, q.moveMessages, newID, oldID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, q.deleteTarget, oldID); err != nil {
			return err
		}
	}
	for _, stmt := range q.renameReceipts {
		if _, err := tx.ExecContext(ctx, stmt, networkID, oldName, newName); err != nil {
			return err
		}
	}
	for _, stmt := range q.deleteReceipts {
		if _, err := tx.ExecContext(ctx, stmt, networkID, oldName); err != nil {
			return err
		}
	}
	return tx.Commit()
}

var sqliteRenameTarget = renameTargetQueries{
	findTarget:   `SELECT id FROM MessageTarget WHERE network = ? AND target = ?`,
	renameTarget: `UPDATE MessageTarget SET target = ? WHERE id = ?`,
	moveMessages: `UPDATE Message SET target = ? WHERE target = ?`,
	deleteTarget: `DELETE FROM MessageTarget WHERE id = ?`,
	renameReceipts: []string{
		`UPDATE ReadReceipt SET target = ?3 WHERE network = ?1 AND target = ?2
			AND NOT EXISTS (SELECT 1 FROM ReadReceipt WHERE network = ?1 AND target = ?3)`,
		`UPDATE DeliveryReceipt SET target = ?3 WHERE network = ?1 AND target = ?2
			AND NOT EXISTS (SELECT 1 FROM DeliveryReceipt AS d WHERE d.network = ?1
				AND d.target = ?3 AND d.client IS DeliveryReceipt.client)`,
	},
	deleteReceipts: []string{
		`DELETE FROM ReadReceipt WHERE network = ? AND target = ?`,
		`DELETE FROM DeliveryReceipt WHERE network = ? AND target = ?`,
	},
}

var postgresRenameTarget = renameTargetQueries{
	findTarget:   `SELECT id FROM "MessageTarget" WHERE network = $1 AND target = $2`,
	renameTarget: `UPDATE "MessageTarget" SET target = $1 WHERE id = $2`,
	moveMessages: `UPDATE "Message" SET target = $1 WHERE target = $2`,
	deleteTarget: `DELETE FROM "MessageTarget" WHERE id = $1`,
	renameReceipts: []string{
		`UPDATE "ReadReceipt" SET target = $3 WHERE network = $1 AND target = $2
			AND NOT EXISTS (SELECT 1 FROM "ReadReceipt" WHERE network = $1 AND target = $3)`,
		`UPDATE "DeliveryReceipt" AS r SET target = $3 WHERE r.network = $1 AND r.target = $2
			AND NOT EXISTS (SELECT 1 FROM "DeliveryReceipt" AS d WHERE d.network = $1
				AND d.target = $3 AND d.client IS NOT DISTINCT FROM r.client)`,
	},
	deleteReceipts: []string{
		`DELETE FROM "ReadReceipt" WHERE network = $1 AND target = $2`,
		`DELETE FROM "DeliveryReceipt" WHERE network = $1 AND target = $2`,
	},
}

func (db *SqliteDB) RenameMessageTarget(ctx context.Context, networkID int64, oldName, newName string) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		if err := renameMessageTarget(ctx, db.db, &sqliteRenameTarget, networkID, oldName, newName); err != nil {
			return err
		}
		db.invalidateTarget(networkID, oldName)
		db.invalidateTarget(networkID, newName)
		return nil
	})
}

func (db *PostgresDB) RenameMessageTarget(ctx context.Context, networkID int64, oldName, newName string) error {
	return withTimeout(ctx, postgresQueryTimeout, func(ctx context.Context) error {
		return renameMessageTarget(ctx, db.db, &postgresRenameTarget, networkID, oldName, newName)
	})
}
