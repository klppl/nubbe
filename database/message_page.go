package database

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/xirc"
)

// MessagePageOptions selects one page of ListMessagePage.
//
// A row is before the cursor when its time is before BeforeTime, or equal to
// it with an ID below BeforeID. Rows sharing a timestamp are thus paged by
// ID, and none is skipped at a page boundary. A zero BeforeTime means no
// upper bound.
type MessagePageOptions struct {
	BeforeTime time.Time
	BeforeID   int64
	AfterTime  time.Time // excluded; zero means no lower bound
	Limit      int
	Sender     string
	Text       string
}

// MessageRow is a stored message with its row ID and stored time.
type MessageRow struct {
	ID   int64
	Time time.Time
	Msg  *irc.Message
}

func (db *SqliteDB) ListMessagePage(ctx context.Context, networkID int64, target string, options *MessagePageOptions) ([]MessageRow, error) {
	ctx, cancel := context.WithTimeout(ctx, sqliteQueryTimeout)
	defer cancel()

	query := `
		SELECT m.id, m.time, m.raw
		FROM Message AS m, MessageTarget AS t
		WHERE m.target = t.id AND t.network = :network AND t.target = :target
			AND m.text IS NOT NULL `
	if !options.BeforeTime.IsZero() {
		// Times are stored as fixed-width strings: they compare in order.
		query += `AND (m.time < :before OR (m.time = :before AND m.id < :beforeID)) `
	}
	if !options.AfterTime.IsZero() {
		query += `AND m.time > :after `
	}
	if options.Sender != "" {
		query += `AND m.sender = :sender `
	}
	if options.Text != "" {
		query += `AND m.id IN (SELECT ROWID FROM MessageFTS WHERE MessageFTS MATCH :text) `
	}
	query += `ORDER BY m.time DESC, m.id DESC LIMIT :limit`

	rows, err := db.db.QueryContext(ctx, query,
		sql.Named("network", networkID),
		sql.Named("target", target),
		sql.Named("before", sqliteTime{options.BeforeTime}),
		sql.Named("beforeID", options.BeforeID),
		sql.Named("after", sqliteTime{options.AfterTime}),
		sql.Named("sender", options.Sender),
		sql.Named("text", quoteFTSQuery(options.Text)),
		sql.Named("limit", options.Limit),
	)
	if err != nil {
		return nil, err
	}
	return scanMessageRows(rows, func(rows *sql.Rows, row *MessageRow, raw *string) error {
		var t sqliteTime
		err := rows.Scan(&row.ID, &t, raw)
		row.Time = t.Time
		return err
	})
}

func (db *PostgresDB) ListMessagePage(ctx context.Context, networkID int64, target string, options *MessagePageOptions) ([]MessageRow, error) {
	ctx, cancel := context.WithTimeout(ctx, postgresQueryTimeout)
	defer cancel()

	params := []interface{}{networkID, target}
	query := `
		SELECT id, time, raw FROM "Message"
		WHERE target = (
			SELECT id FROM "MessageTarget"
			WHERE network = $1 AND target = $2
		) AND text IS NOT NULL `
	if !options.BeforeTime.IsZero() {
		params = append(params, options.BeforeTime, options.BeforeID)
		query += fmt.Sprintf(`AND (time < $%d OR (time = $%d AND id < $%d)) `, len(params)-1, len(params)-1, len(params))
	}
	if !options.AfterTime.IsZero() {
		params = append(params, options.AfterTime)
		query += fmt.Sprintf(`AND time > $%d `, len(params))
	}
	if options.Sender != "" {
		params = append(params, options.Sender)
		query += fmt.Sprintf(`AND sender = $%d `, len(params))
	}
	if options.Text != "" {
		params = append(params, options.Text)
		query += fmt.Sprintf(`AND text_search @@ plainto_tsquery('search_simple', $%d) `, len(params))
	}
	params = append(params, options.Limit)
	query += fmt.Sprintf(`ORDER BY time DESC, id DESC LIMIT $%d`, len(params))

	rows, err := db.db.QueryContext(ctx, query, params...)
	if err != nil {
		return nil, err
	}
	return scanMessageRows(rows, func(rows *sql.Rows, row *MessageRow, raw *string) error {
		return rows.Scan(&row.ID, &row.Time, raw)
	})
}

// scanMessageRows reads rows ordered newest first and returns them oldest
// first.
func scanMessageRows(rows *sql.Rows, scan func(*sql.Rows, *MessageRow, *string) error) ([]MessageRow, error) {
	defer rows.Close()
	var out []MessageRow
	for rows.Next() {
		var row MessageRow
		var raw string
		if err := scan(rows, &row, &raw); err != nil {
			return nil, err
		}
		msg, err := xirc.ParseMessage(raw)
		if err != nil {
			return nil, err
		}
		row.Msg = msg
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.Reverse(out)
	return out, nil
}
