package database

import (
	"context"
	"database/sql"

	"github.com/klppl/nubbe/adminapi"
)

type AppPasswordStore struct {
	db     *sql.DB
	sqlite bool
}

func (db *SqliteDB) AppPasswords() AppPasswordStore {
	return AppPasswordStore{db: db.db, sqlite: true}
}

func (db *PostgresDB) AppPasswords() AppPasswordStore {
	return AppPasswordStore{db: db.db}
}

func (s AppPasswordStore) Create(ctx context.Context, userID int64, app adminapi.AppPassword, digest string) (bool, error) {
	var created any = app.CreatedAt
	if s.sqlite {
		created = sqliteTime{app.CreatedAt}
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO AppPassword(id, user_id, name, digest, created_at)
        VALUES ($1, $2, $3, $4, $5) ON CONFLICT (user_id, name) DO NOTHING`, app.ID, userID, app.Name, digest, created)
	return appPasswordAffected(res, err)
}

func (s AppPasswordStore) List(ctx context.Context, userID int64) ([]adminapi.AppPassword, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, created_at FROM AppPassword WHERE user_id = $1 ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []adminapi.AppPassword{}
	for rows.Next() {
		var item adminapi.AppPassword
		var created sqliteTime
		var when any = &item.CreatedAt
		if s.sqlite {
			when = &created
		}
		if err := rows.Scan(&item.ID, &item.Name, when); err != nil {
			return nil, err
		}
		if s.sqlite {
			item.CreatedAt = created.Time
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s AppPasswordStore) Lookup(ctx context.Context, username, digest string) (id, name string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT p.id, p.name FROM AppPassword p JOIN "User" u ON p.user_id = u.id
        WHERE u.username = $1 AND u.enabled AND p.digest = $2`, username, digest).Scan(&id, &name)
	return
}

func (s AppPasswordStore) Exists(ctx context.Context, userID int64, id string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM AppPassword WHERE user_id = $1 AND id = $2)`, userID, id).Scan(&exists)
	return exists, err
}

func (s AppPasswordStore) Delete(ctx context.Context, userID int64, id string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM AppPassword WHERE user_id = $1 AND id = $2`, userID, id)
	return appPasswordAffected(res, err)
}

func appPasswordAffected(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	count, err := res.RowsAffected()
	return count == 1, err
}
