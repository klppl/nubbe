package database

import (
	"database/sql"

	"github.com/klppl/nubbe/xirc"
)

// backfillMessageTags decodes tags with the same parser as history playback.
// Close each batch before updating it so the transaction never has to write
// while a cursor is open. Invalid legacy lines have no searchable msgid.
func backfillMessageTags(tx *sql.Tx, table, update string) error {
	stmt, err := tx.Prepare(update)
	if err != nil {
		return err
	}
	defer stmt.Close()

	type tag struct {
		id    int64
		value string
	}
	var cursor int64
	for {
		rows, err := tx.Query("SELECT id, raw FROM "+table+" WHERE id > $1 AND raw LIKE "+`'@%msgid=% %'`+" ORDER BY id LIMIT 512", cursor)
		if err != nil {
			return err
		}
		var tags []tag
		previous := cursor
		for rows.Next() {
			var raw string
			if err := rows.Scan(&cursor, &raw); err != nil {
				rows.Close()
				return err
			}
			if msg, err := xirc.ParseMessage(raw); err == nil && msg.Tags["msgid"] != "" {
				tags = append(tags, tag{cursor, msg.Tags["msgid"]})
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if cursor == previous {
			return nil
		}
		for _, tag := range tags {
			if _, err := stmt.Exec(tag.value, tag.id); err != nil {
				return err
			}
		}
	}
}
