package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// UserUpdate contains the fields explicitly written by a profile or account update.
type UserUpdate struct {
	Password, Nick, Realname *string
	Admin, Enabled           *bool
	MaxNetworks              *int
	AwayMessage              *string
	AwayDelay                *int
	AwayNick                 *string
	Buffextras               *bool
}

func (update UserUpdate) Apply(u *User) {
	if update.Password != nil {
		u.Password = *update.Password
	}
	if update.Nick != nil {
		u.Nick = *update.Nick
	}
	if update.Realname != nil {
		u.Realname = *update.Realname
	}
	if update.Admin != nil {
		u.Admin = *update.Admin
	}
	if update.Enabled != nil {
		u.Enabled = *update.Enabled
	}
	if update.MaxNetworks != nil {
		u.MaxNetworks = *update.MaxNetworks
	}
	if update.AwayMessage != nil {
		u.AwayMessage = *update.AwayMessage
	}
	if update.AwayDelay != nil {
		u.AwayDelay = *update.AwayDelay
	}
	if update.AwayNick != nil {
		u.AwayNick = *update.AwayNick
	}
	if update.Buffextras != nil {
		u.Buffextras = *update.Buffextras
	}
}

func updateUser(ctx context.Context, db configExecutor, id int64, update UserUpdate) error {
	var assignments []string
	var args []any
	set := func(column string, value any) {
		args = append(args, value)
		assignments = append(assignments, fmt.Sprintf("%s = $%d", column, len(args)))
	}
	if update.Password != nil {
		set("password", toNullString(*update.Password))
	}
	if update.Nick != nil {
		set("nick", toNullString(*update.Nick))
	}
	if update.Realname != nil {
		set("realname", toNullString(*update.Realname))
	}
	if update.Admin != nil {
		set("admin", *update.Admin)
	}
	if update.Enabled != nil {
		set("enabled", *update.Enabled)
	}
	if update.MaxNetworks != nil {
		set("max_networks", *update.MaxNetworks)
	}
	if update.AwayMessage != nil {
		set("away_message", toNullString(*update.AwayMessage))
	}
	if update.AwayDelay != nil {
		set("away_delay", *update.AwayDelay)
	}
	if update.AwayNick != nil {
		set("away_nick", toNullString(*update.AwayNick))
	}
	if update.Buffextras != nil {
		set("buffextras", *update.Buffextras)
	}
	if len(args) == 0 {
		return nil
	}
	args = append(args, id)
	res, err := db.ExecContext(ctx, `UPDATE "User" SET `+strings.Join(assignments, ", ")+fmt.Sprintf(" WHERE id = $%d", len(args)), args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func compareAndSwapUserPassword(ctx context.Context, db *sql.DB, id int64, oldHash, newHash string) (bool, error) {
	res, err := db.ExecContext(ctx, `UPDATE "User" SET password = $1 WHERE id = $2
		AND (password = $3 OR (password IS NULL AND $3 IS NULL))`, toNullString(newHash), id, toNullString(oldHash))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
