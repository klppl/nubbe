//go:build !nosqlite

package database

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/prometheus/client_golang/prometheus"
	promcollectors "github.com/prometheus/client_golang/prometheus/collectors"
	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/xirc"
)

const SqliteEnabled = true

const sqliteQueryTimeout = 5 * time.Second

const sqliteTimeLayout = "2006-01-02T15:04:05.000Z"
const sqliteTimeFormat = "%Y-%m-%dT%H:%M:%fZ"

type sqliteTime struct {
	time.Time
}

var (
	_ sql.Scanner      = (*sqliteTime)(nil)
	_ sqldriver.Valuer = sqliteTime{}
)

func (t *sqliteTime) Scan(value interface{}) error {
	if value == nil {
		t.Time = time.Time{}
		return nil
	}
	if s, ok := value.(string); ok {
		tt, err := time.Parse(sqliteTimeLayout, s)
		if err != nil {
			return err
		}
		t.Time = tt
		return nil
	}
	return fmt.Errorf("cannot scan time from type %T", value)
}

func (t sqliteTime) Value() (sqldriver.Value, error) {
	if t.Time.IsZero() {
		return nil, nil
	}
	return t.UTC().Format(sqliteTimeLayout), nil
}

//go:embed sqlite_schema.sql
var sqliteSchema string

const sqliteTargetCacheMax = 4096

type sqliteTargetKey struct {
	networkID int64
	target    string
}

type SqliteDB struct {
	db *sql.DB

	stmtMu           sync.Mutex
	insertMsgStmt    *sql.Stmt
	upsertTargetStmt *sql.Stmt
	selectTargetStmt *sql.Stmt

	targetCacheMu sync.RWMutex
	targetCache   map[sqliteTargetKey]int64
}

func OpenSqliteDB(source string) (Database, error) {
	sqlSqliteDB, err := sql.Open(sqliteDriver, source+"?"+sqliteOptions)
	if err != nil {
		return nil, err
	}

	// SQLite allows one writer at a time; a single pooled connection avoids
	// SQLITE_BUSY contention between concurrent writers and keeps prepared
	// statements warm. It is also required for :memory: databases.
	sqlSqliteDB.SetMaxOpenConns(1)
	sqlSqliteDB.SetMaxIdleConns(1)

	db := &SqliteDB{db: sqlSqliteDB}
	if err := db.upgrade(); err != nil {
		sqlSqliteDB.Close()
		return nil, err
	}

	return db, nil
}

func OpenTempSqliteDB() (Database, error) {
	return OpenSqliteDB(":memory:")
}

func (db *SqliteDB) Close() error {
	db.closeStmts()
	return db.db.Close()
}

func (db *SqliteDB) closeStmts() {
	db.stmtMu.Lock()
	defer db.stmtMu.Unlock()
	for _, s := range []*sql.Stmt{db.insertMsgStmt, db.upsertTargetStmt, db.selectTargetStmt} {
		if s != nil {
			s.Close()
		}
	}
	db.insertMsgStmt = nil
	db.upsertTargetStmt = nil
	db.selectTargetStmt = nil
}

func (db *SqliteDB) ensureMessageStmts() (insertStmt, upsertStmt, selectStmt *sql.Stmt, err error) {
	db.stmtMu.Lock()
	defer db.stmtMu.Unlock()
	if db.insertMsgStmt != nil {
		return db.insertMsgStmt, db.upsertTargetStmt, db.selectTargetStmt, nil
	}
	insertStmt, err = db.db.Prepare(`
		INSERT INTO Message(target, raw, time, sender, text, msgid)
		VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return nil, nil, nil, err
	}
	upsertStmt, err = db.db.Prepare(`
		INSERT INTO MessageTarget(network, target)
		VALUES (?, ?)
		ON CONFLICT DO NOTHING`)
	if err != nil {
		insertStmt.Close()
		return nil, nil, nil, err
	}
	selectStmt, err = db.db.Prepare(`
		SELECT id FROM MessageTarget WHERE network = ? AND target = ?`)
	if err != nil {
		insertStmt.Close()
		upsertStmt.Close()
		return nil, nil, nil, err
	}
	db.insertMsgStmt = insertStmt
	db.upsertTargetStmt = upsertStmt
	db.selectTargetStmt = selectStmt
	return insertStmt, upsertStmt, selectStmt, nil
}

func (db *SqliteDB) lookupCachedTarget(networkID int64, name string) (int64, bool) {
	db.targetCacheMu.RLock()
	id, ok := db.targetCache[sqliteTargetKey{networkID: networkID, target: name}]
	db.targetCacheMu.RUnlock()
	return id, ok
}

func (db *SqliteDB) cacheTarget(networkID int64, name string, id int64) {
	db.targetCacheMu.Lock()
	if db.targetCache == nil {
		db.targetCache = make(map[sqliteTargetKey]int64)
	} else if len(db.targetCache) >= sqliteTargetCacheMax {
		clear(db.targetCache)
	}
	db.targetCache[sqliteTargetKey{networkID: networkID, target: name}] = id
	db.targetCacheMu.Unlock()
}

func (db *SqliteDB) invalidateAllTargets() {
	db.targetCacheMu.Lock()
	clear(db.targetCache)
	db.targetCacheMu.Unlock()
}

func (db *SqliteDB) invalidateNetworkTargets(networkID int64) {
	db.targetCacheMu.Lock()
	for k := range db.targetCache {
		if k.networkID == networkID {
			delete(db.targetCache, k)
		}
	}
	db.targetCacheMu.Unlock()
}

func (db *SqliteDB) invalidateTarget(networkID int64, name string) {
	db.targetCacheMu.Lock()
	delete(db.targetCache, sqliteTargetKey{networkID: networkID, target: name})
	db.targetCacheMu.Unlock()
}

func (db *SqliteDB) resolveMessageTargetID(ctx context.Context, networkID int64, name string, upsertStmt, selectStmt *sql.Stmt) (int64, error) {
	if id, ok := db.lookupCachedTarget(networkID, name); ok {
		return id, nil
	}
	var id int64
	err := selectStmt.QueryRowContext(ctx, networkID, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		res, execErr := upsertStmt.ExecContext(ctx, networkID, name)
		if execErr != nil {
			return 0, execErr
		}
		if n, _ := res.RowsAffected(); n > 0 {
			id, err = res.LastInsertId()
		} else {
			err = selectStmt.QueryRowContext(ctx, networkID, name).Scan(&id)
		}
	}
	if err != nil {
		return 0, err
	}
	db.cacheTarget(networkID, name, id)
	return id, nil
}

func (db *SqliteDB) upgrade() error {
	var version int
	if err := db.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("failed to query schema version: %v", err)
	}

	if version == len(sqliteMigrations) {
		return nil
	} else if version > len(sqliteMigrations) {
		return fmt.Errorf("nubbe (version %d) older than schema (version %d)", len(sqliteMigrations), version)
	}

	tx, err := db.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if version == 0 {
		if _, err := tx.Exec(sqliteSchema); err != nil {
			return fmt.Errorf("failed to initialize schema: %v", err)
		}
	} else {
		for i := version; i < len(sqliteMigrations); i++ {
			if _, err := tx.Exec(sqliteMigrations[i]); err != nil {
				return fmt.Errorf("failed to execute migration #%v: %v", i, err)
			}
			if sqliteMigrations[i] == sqliteMessageIDMigration {
				if err := seedSqliteMessageSequence(tx); err != nil {
					return fmt.Errorf("failed to seed SQLite message sequence: %w", err)
				}
			}
			if sqliteMigrations[i] == sqliteIndexedMsgIDMigration {
				if err := backfillMessageTags(tx, `Message`, `UPDATE Message SET msgid = ? WHERE id = ?`); err != nil {
					return fmt.Errorf("failed to backfill msgid tags: %w", err)
				}
			}
		}
	}

	// For some reason prepared statements don't work here
	_, err = tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", len(sqliteMigrations)))
	if err != nil {
		return fmt.Errorf("failed to bump schema version: %v", err)
	}

	return tx.Commit()
}

// seedSqliteMessageSequence accounts for messages that retention removed before
// the migration. Copying Message already recorded the highest surviving ID.
func seedSqliteMessageSequence(tx *sql.Tx) error {
	rows, err := tx.Query(`
		SELECT internal_msgid FROM DeliveryReceipt
		UNION ALL
		SELECT detached_internal_msgid FROM Channel WHERE detached_internal_msgid IS NOT NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()

	var highWater int64
	for rows.Next() {
		var cursor string
		if err := rows.Scan(&cursor); err != nil {
			return err
		}
		highWater = max(highWater, legacySqliteMessageID(cursor))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if highWater == 0 {
		return nil
	}
	if _, err := tx.Exec(`
		INSERT INTO sqlite_sequence(name, seq)
		SELECT 'Message', 0 WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'Message')`); err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE sqlite_sequence SET seq = MAX(seq, ?) WHERE name = 'Message'`, highWater)
	return err
}

// legacySqliteMessageID reads the v0 BARE cursor from msgstore. Its fields
// are version, zigzag-encoded network ID, target string, store type, and ID.
func legacySqliteMessageID(cursor string) int64 {
	data, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0
	}
	version, n := binary.Uvarint(data)
	if n <= 0 || version != 0 {
		return 0
	}
	data = data[n:]
	_, n = binary.Uvarint(data)
	if n <= 0 {
		return 0
	}
	data = data[n:]
	length, n := binary.Uvarint(data)
	if n <= 0 || length > uint64(len(data)-n) {
		return 0
	}
	data = data[n+int(length):]
	store, n := binary.Uvarint(data)
	if n <= 0 || store != 3 { // SQLite and PostgreSQL use store type 3.
		return 0
	}
	data = data[n:]
	id, n := binary.Uvarint(data)
	if n <= 0 || n != len(data) || id > math.MaxInt64 {
		return 0
	}
	return int64(id)
}

func (db *SqliteDB) RegisterMetrics(r prometheus.Registerer) error {
	return r.Register(promcollectors.NewDBStatsCollector(db.db, "main"))
}

func scanSqliteUser(s rowScanner) (User, error) {
	return scanUser(s, new(sqliteTime), new(sqliteTime),
		func(t *sqliteTime) time.Time { return t.Time },
		func(t *sqliteTime) time.Time { return t.Time })
}

func (db *SqliteDB) Stats(ctx context.Context) (*DatabaseStats, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) (*DatabaseStats, error) {
		var stats DatabaseStats
		row := db.db.QueryRowContext(ctx, `SELECT
			(SELECT COUNT(*) FROM User) AS users,
			(SELECT COUNT(*) FROM Network) AS networks,
			(SELECT COUNT(*) FROM Channel) AS channels`)
		if err := row.Scan(&stats.Users, &stats.Networks, &stats.Channels); err != nil {
			return nil, err
		}

		return &stats, nil
	})
}

func (db *SqliteDB) ListUsers(ctx context.Context) ([]User, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) ([]User, error) {
		rows, err := db.db.QueryContext(ctx, `SELECT `+userSelectColumns+` FROM User`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var users []User
		for rows.Next() {
			user, err := scanSqliteUser(rows)
			if err != nil {
				return nil, err
			}
			users = append(users, user)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}

		return users, nil
	})
}

func (db *SqliteDB) GetUser(ctx context.Context, username string) (*User, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) (*User, error) {
		row := db.db.QueryRowContext(ctx,
			`SELECT `+userSelectColumns+` FROM User WHERE username = ?`,
			username)
		user, err := scanSqliteUser(row)
		if err != nil {
			return nil, err
		}
		return &user, nil
	})
}

func (db *SqliteDB) GetUsernameByID(ctx context.Context, id int64) (string, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) (string, error) {
		var username string
		row := db.db.QueryRowContext(ctx,
			`SELECT username
			FROM User
			WHERE id = ?`,
			id)
		if err := row.Scan(&username); err != nil {
			return "", err
		}
		return username, nil
	})
}

func (db *SqliteDB) ListInactiveUsernames(ctx context.Context, limit time.Time) ([]string, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) ([]string, error) {
		rows, err := db.db.QueryContext(ctx,
			"SELECT username FROM User WHERE coalesce(downstream_interacted_at, created_at) < ?",
			sqliteTime{limit})
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var usernames []string
		for rows.Next() {
			var username string
			if err := rows.Scan(&username); err != nil {
				return nil, err
			}
			usernames = append(usernames, username)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}

		return usernames, nil
	})
}

func (db *SqliteDB) StoreUser(ctx context.Context, user *User) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		now := time.Now()
		password := toNullString(user.Password)
		nick := toNullString(user.Nick)
		realname := toNullString(user.Realname)
		downstreamInteractedAt := sqliteTime{user.DownstreamInteractedAt}
		awayMessage := toNullString(user.AwayMessage)
		awayNick := toNullString(user.AwayNick)

		if user.ID != 0 {
			_, err := db.db.ExecContext(ctx, `
				UPDATE User
				SET password = ?, admin = ?, nick = ?,
					realname = ?, enabled = ?,
					downstream_interacted_at = ?,
					max_networks = ?, away_message = ?,
					away_delay = ?, away_nick = ?,
					buffextras = ?
				WHERE username = ?`,
				password, user.Admin, nick, realname, user.Enabled,
				downstreamInteractedAt, user.MaxNetworks, awayMessage,
				user.AwayDelay, awayNick, user.Buffextras, user.Username)
			return err
		}

		historyID := newHistoryID()
		res, err := db.db.ExecContext(ctx, `
			INSERT INTO
			User(username, password, admin, nick, realname, created_at,
				enabled, downstream_interacted_at, max_networks, away_message,
				away_delay, away_nick, buffextras, history_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			user.Username, password, user.Admin, nick, realname, sqliteTime{now},
			user.Enabled, downstreamInteractedAt, user.MaxNetworks, awayMessage,
			user.AwayDelay, awayNick, user.Buffextras, historyID)
		if err != nil {
			return err
		}
		user.ID, err = res.LastInsertId()
		user.CreatedAt = now
		user.HistoryID = historyID
		return err
	})
}

func (db *SqliteDB) UpdateUser(ctx context.Context, id int64, update UserUpdate) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		return updateUser(ctx, db.db, id, update)
	})
}

func (db *SqliteDB) UpdateUserInteraction(ctx context.Context, id int64, at time.Time) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		_, err := db.db.ExecContext(ctx, `UPDATE User SET downstream_interacted_at = ? WHERE id = ?`, sqliteTime{at}, id)
		return err
	})
}

func (db *SqliteDB) CompareAndSwapUserPassword(ctx context.Context, id int64, oldHash, newHash string) (bool, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) (bool, error) {
		return compareAndSwapUserPassword(ctx, db.db, id, oldHash, newHash)
	})
}

func (db *SqliteDB) DeleteUser(ctx context.Context, id int64) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		tx, err := db.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()

		_, err = tx.ExecContext(ctx, `DELETE FROM DeliveryReceipt
			WHERE id IN (
				SELECT DeliveryReceipt.id
				FROM DeliveryReceipt
				JOIN Network ON DeliveryReceipt.network = Network.id
				WHERE Network.user = ?
			)`, id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, `DELETE FROM ReadReceipt
			WHERE id IN (
				SELECT ReadReceipt.id
				FROM ReadReceipt
				JOIN Network ON ReadReceipt.network = Network.id
				WHERE Network.user = ?
			)`, id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, `DELETE FROM Message
			WHERE id IN (
				SELECT Message.id
				FROM Message, MessageTarget, Network
				WHERE Message.target = MessageTarget.id
				AND MessageTarget.network = Network.id
				AND Network.user = ?
			)`, id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, `DELETE FROM MessageTarget
			WHERE id IN (
				SELECT MessageTarget.id
				FROM MessageTarget, Network
				WHERE MessageTarget.network = Network.id
				AND Network.user = ?
			)`, id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, `DELETE FROM WebPushSubscription
			WHERE user = ?`, id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, `DELETE FROM DebugTarget
			WHERE user = ?`, id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, `DELETE FROM DeviceCertificate
			WHERE user = ?`, id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, `DELETE FROM PluginData
			WHERE user = ?`, id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, `DELETE FROM Channel
			WHERE id IN (
				SELECT Channel.id
				FROM Channel
				JOIN Network ON Channel.network = Network.id
				WHERE Network.user = ?
			)`, id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, "DELETE FROM Network WHERE user = ?", id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, "DELETE FROM User WHERE id = ?", id)
		if err != nil {
			return err
		}

		if err := tx.Commit(); err != nil {
			return err
		}
		db.invalidateAllTargets()
		return nil
	})
}

func (db *SqliteDB) ListNetworks(ctx context.Context, userID int64) ([]Network, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) ([]Network, error) {
		rows, err := db.db.QueryContext(ctx, `SELECT `+networkSelectColumns+` FROM Network WHERE user = ?`, userID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var networks []Network
		for rows.Next() {
			net, err := scanNetwork(rows)
			if err != nil {
				return nil, err
			}
			networks = append(networks, net)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}

		return networks, nil
	})
}

func (db *SqliteDB) StoreNetwork(ctx context.Context, userID int64, network *Network) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		return storeNetworkSqlite(ctx, db.db, userID, network)
	})
}

func storeNetworkSqlite(ctx context.Context, db configExecutor, userID int64, network *Network) error {
	var saslMechanism, saslPlainUsername, saslPlainPassword sql.NullString
	if network.SASL.Mechanism != "" {
		saslMechanism = toNullString(network.SASL.Mechanism)
		switch network.SASL.Mechanism {
		case "PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512":
			saslPlainUsername = toNullString(network.SASL.Plain.Username)
			saslPlainPassword = toNullString(network.SASL.Plain.Password)
			network.SASL.External.CertBlob = nil
			network.SASL.External.PrivKeyBlob = nil
		case "EXTERNAL":
			// keep saslPlain* nil
		default:
			return fmt.Errorf("nubbe: cannot store network: unsupported SASL mechanism %q", network.SASL.Mechanism)
		}
	}

	var buffextras sql.NullBool
	if network.Buffextras != nil {
		buffextras = sql.NullBool{Bool: *network.Buffextras, Valid: true}
	}

	name := toNullString(network.Name)
	nick := toNullString(network.Nick)
	username := toNullString(network.Username)
	realname := toNullString(network.Realname)
	certfp := toNullString(network.CertFP)
	pass := toNullString(network.Pass)
	connectCommands := toNullString(strings.Join(network.ConnectCommands, "\r\n"))
	proxy := toNullString(network.Proxy)
	awayMessage := toNullString(network.AwayMessage)
	awayNick := toNullString(network.AwayNick)

	if network.ID != 0 {
		_, err := db.ExecContext(ctx, `
			UPDATE Network
			SET name = ?, addr = ?, nick = ?, username = ?,
				realname = ?, certfp = ?, pass = ?, connect_commands = ?,
				sasl_mechanism = ?, sasl_plain_username = ?, sasl_plain_password = ?,
				sasl_external_cert = ?, sasl_external_key = ?,
				auto_away = ?, enabled = ?,
				tls_insecure_skip_verify = ?, proxy = ?,
				away_message = ?, away_delay = ?, away_nick = ?,
				buffextras = ?
			WHERE id = ?`,
			name, network.Addr, nick, username,
			realname, certfp, pass, connectCommands,
			saslMechanism, saslPlainUsername, saslPlainPassword,
			network.SASL.External.CertBlob, network.SASL.External.PrivKeyBlob,
			network.AutoAway, network.Enabled,
			network.TLSInsecureSkipVerify, proxy,
			awayMessage, network.AwayDelay, awayNick,
			buffextras, network.ID)
		return err
	}

	historyID := newHistoryID()
	res, err := db.ExecContext(ctx, `
		INSERT INTO Network(user, name, addr, nick, username, realname, certfp, pass,
			connect_commands, sasl_mechanism, sasl_plain_username,
			sasl_plain_password, sasl_external_cert, sasl_external_key, auto_away, enabled,
			tls_insecure_skip_verify, proxy, away_message, away_delay, away_nick, buffextras, history_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		userID, name, network.Addr, nick, username, realname, certfp, pass,
		connectCommands, saslMechanism, saslPlainUsername,
		saslPlainPassword, network.SASL.External.CertBlob, network.SASL.External.PrivKeyBlob,
		network.AutoAway, network.Enabled, network.TLSInsecureSkipVerify, proxy,
		awayMessage, network.AwayDelay, awayNick, buffextras, historyID)
	if err != nil {
		return err
	}
	network.ID, err = res.LastInsertId()
	network.HistoryID = historyID
	return err
}

func (db *SqliteDB) DeleteNetwork(ctx context.Context, id int64) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		tx, err := db.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()

		if _, err := tx.ExecContext(ctx, `DELETE FROM DebugTarget WHERE (user, network) IN
			(SELECT user, coalesce(nullif(name, ''), addr) FROM Network WHERE id = ?)`, id); err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, "DELETE FROM Message WHERE target IN (SELECT id FROM MessageTarget WHERE network = ?)", id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, "DELETE FROM MessageTarget WHERE network = ?", id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, "DELETE FROM WebPushSubscription WHERE network = ?", id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, "DELETE FROM DeliveryReceipt WHERE network = ?", id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, "DELETE FROM ReadReceipt WHERE network = ?", id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, "DELETE FROM Channel WHERE network = ?", id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, "DELETE FROM PluginData WHERE network = ?", id)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, "DELETE FROM Network WHERE id = ?", id)
		if err != nil {
			return err
		}

		if err := tx.Commit(); err != nil {
			return err
		}
		db.invalidateNetworkTargets(id)
		return nil
	})
}

func (db *SqliteDB) ListChannels(ctx context.Context, networkID int64) ([]Channel, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) ([]Channel, error) {
		rows, err := db.db.QueryContext(ctx, `SELECT
				id, name, key, detached, detached_internal_msgid,
				relay_detached, reattach_on, detach_after, detach_on
			FROM Channel
			WHERE network = ?`, networkID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var channels []Channel
		for rows.Next() {
			var ch Channel
			var key, detachedInternalMsgID sql.NullString
			var detachAfter int64
			if err := rows.Scan(&ch.ID, &ch.Name, &key, &ch.Detached, &detachedInternalMsgID, &ch.RelayDetached, &ch.ReattachOn, &detachAfter, &ch.DetachOn); err != nil {
				return nil, err
			}
			ch.Key = key.String
			ch.DetachedInternalMsgID = detachedInternalMsgID.String
			ch.DetachAfter = time.Duration(detachAfter) * time.Second
			channels = append(channels, ch)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}

		return channels, nil
	})
}

func (db *SqliteDB) StoreChannel(ctx context.Context, networkID int64, ch *Channel) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		return storeChannelSqlite(ctx, db.db, networkID, ch)
	})
}

func storeChannelSqlite(ctx context.Context, db configExecutor, networkID int64, ch *Channel) error {
	key := toNullString(ch.Key)
	detachedInternalMsgID := toNullString(ch.DetachedInternalMsgID)
	detachAfter := int64(math.Ceil(ch.DetachAfter.Seconds()))

	if ch.ID != 0 {
		_, err := db.ExecContext(ctx, `UPDATE Channel
			SET network = ?, name = ?, key = ?, detached = ?,
				detached_internal_msgid = ?, relay_detached = ?,
				reattach_on = ?, detach_after = ?, detach_on = ?
			WHERE id = ?`,
			networkID, ch.Name, key, ch.Detached, detachedInternalMsgID,
			ch.RelayDetached, ch.ReattachOn, detachAfter, ch.DetachOn, ch.ID)
		return err
	}

	res, err := db.ExecContext(ctx, `INSERT INTO Channel(network, name, key, detached, detached_internal_msgid, relay_detached, reattach_on, detach_after, detach_on)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		networkID, ch.Name, key, ch.Detached, detachedInternalMsgID,
		ch.RelayDetached, ch.ReattachOn, detachAfter, ch.DetachOn)
	if err != nil {
		return err
	}
	ch.ID, err = res.LastInsertId()
	return err
}

func (db *SqliteDB) DeleteChannel(ctx context.Context, id int64) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		_, err := db.db.ExecContext(ctx, "DELETE FROM Channel WHERE id = ?", id)
		return err
	})
}

func (db *SqliteDB) GetDeviceCertificate(ctx context.Context, fingerprint []byte) (int64, *DeviceCertificate, error) {
	var (
		user int64
		cert *DeviceCertificate
	)
	err := withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		c := &DeviceCertificate{Fingerprint: fingerprint}
		var lastUsed sqliteTime
		err := db.db.QueryRowContext(ctx, `
			SELECT user, id, label, last_used, last_ip
			FROM DeviceCertificate
			WHERE fingerprint = ?`, fingerprint).Scan(&user, &c.ID, &c.Label, &lastUsed, &c.LastIP)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		c.LastUsed = lastUsed.Time
		cert = c
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return user, cert, nil
}

func (db *SqliteDB) ListDeviceCertificates(ctx context.Context, userID int64) ([]DeviceCertificate, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) ([]DeviceCertificate, error) {
		rows, err := db.db.QueryContext(ctx, `
			SELECT id, label, fingerprint, last_used, last_ip
			FROM DeviceCertificate
			WHERE user = ?`, userID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var certs []DeviceCertificate
		for rows.Next() {
			var cert DeviceCertificate
			var lastUsed sqliteTime
			if err := rows.Scan(&cert.ID, &cert.Label, &cert.Fingerprint, &lastUsed, &cert.LastIP); err != nil {
				return nil, err
			}
			cert.LastUsed = lastUsed.Time
			certs = append(certs, cert)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}

		return certs, nil
	})
}

func (db *SqliteDB) StoreDeviceCertificate(ctx context.Context, userID int64, cert *DeviceCertificate) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		lastUsed := sqliteTime{cert.LastUsed}

		var err error
		if cert.ID != 0 {
			_, err = db.db.ExecContext(ctx, `
				UPDATE DeviceCertificate
				SET label = ?, fingerprint = ?, last_used = ?, last_ip = ?
				WHERE id = ?`,
				cert.Label, cert.Fingerprint, lastUsed, cert.LastIP, cert.ID)
		} else {
			var res sql.Result
			res, err = db.db.ExecContext(ctx, `
				INSERT INTO DeviceCertificate(user, label, fingerprint, last_used, last_ip)
				VALUES (?, ?, ?, ?, ?)`,
				userID, cert.Label, cert.Fingerprint, lastUsed, cert.LastIP)
			if err == nil {
				cert.ID, err = res.LastInsertId()
			}
		}
		if isSqliteErrUnique(err) {
			return ErrDuplicateDeviceCertificate
		}
		return err
	})
}

func (db *SqliteDB) DeleteDeviceCertificate(ctx context.Context, userID int64, fingerprint []byte) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		_, err := db.db.ExecContext(ctx, "DELETE FROM DeviceCertificate WHERE user = ? AND fingerprint = ?", userID, fingerprint)
		return err
	})
}

func (db *SqliteDB) ListDeliveryReceipts(ctx context.Context, networkID int64) ([]DeliveryReceipt, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) ([]DeliveryReceipt, error) {
		rows, err := db.db.QueryContext(ctx, `
			SELECT id, target, client, internal_msgid
			FROM DeliveryReceipt
			WHERE network = ?`, networkID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var receipts []DeliveryReceipt
		for rows.Next() {
			var rcpt DeliveryReceipt
			var client sql.NullString
			if err := rows.Scan(&rcpt.ID, &rcpt.Target, &client, &rcpt.InternalMsgID); err != nil {
				return nil, err
			}
			rcpt.Client = client.String
			receipts = append(receipts, rcpt)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}

		return receipts, nil
	})
}

func (db *SqliteDB) StoreClientDeliveryReceipts(ctx context.Context, networkID int64, client string, receipts []DeliveryReceipt) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		tx, err := db.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()

		nullClient := toNullString(client)
		_, err = tx.ExecContext(ctx, "DELETE FROM DeliveryReceipt WHERE network = ? AND client IS ?",
			networkID, nullClient)
		if err != nil {
			return err
		}

		for i := range receipts {
			rcpt := &receipts[i]

			res, err := tx.ExecContext(ctx, `
				INSERT INTO DeliveryReceipt(network, target, client, internal_msgid)
				VALUES (?, ?, ?, ?)`,
				networkID, rcpt.Target, nullClient, rcpt.InternalMsgID)
			if err != nil {
				return err
			}
			rcpt.ID, err = res.LastInsertId()
			if err != nil {
				return err
			}
		}

		return tx.Commit()
	})
}

func (db *SqliteDB) GetReadReceipt(ctx context.Context, networkID int64, name string) (*ReadReceipt, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) (*ReadReceipt, error) {
		receipt := &ReadReceipt{
			Target: name,
		}

		row := db.db.QueryRowContext(ctx, `
			SELECT id, timestamp FROM ReadReceipt WHERE network = ? AND target = ?`,
			networkID, name)
		var timestamp sqliteTime
		if err := row.Scan(&receipt.ID, &timestamp); err != nil {
			if err == sql.ErrNoRows {
				return nil, nil
			}
			return nil, err
		}
		receipt.Timestamp = timestamp.Time
		return receipt, nil
	})
}

func (db *SqliteDB) StoreReadReceipt(ctx context.Context, networkID int64, receipt *ReadReceipt) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		ts := sqliteTime{receipt.Timestamp}
		if receipt.ID != 0 {
			_, err := db.db.ExecContext(ctx, `
				UPDATE ReadReceipt SET timestamp = ? WHERE id = ?`,
				ts, receipt.ID)
			return err
		}

		res, err := db.db.ExecContext(ctx, `
			INSERT INTO
			ReadReceipt(network, target, timestamp)
			VALUES (?, ?, ?)`,
			networkID, receipt.Target, ts)
		if err != nil {
			return err
		}
		receipt.ID, err = res.LastInsertId()
		return err
	})
}

func (db *SqliteDB) ListWebPushConfigs(ctx context.Context) ([]WebPushConfig, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) ([]WebPushConfig, error) {
		rows, err := db.db.QueryContext(ctx, `
			SELECT id, vapid_key_public, vapid_key_private
			FROM WebPushConfig`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var configs []WebPushConfig
		for rows.Next() {
			var config WebPushConfig
			if err := rows.Scan(&config.ID, &config.VAPIDKeys.Public, &config.VAPIDKeys.Private); err != nil {
				return nil, err
			}
			configs = append(configs, config)
		}

		return configs, rows.Err()
	})
}

func (db *SqliteDB) StoreWebPushConfig(ctx context.Context, config *WebPushConfig) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		if config.ID != 0 {
			return fmt.Errorf("cannot update a WebPushConfig")
		}

		res, err := db.db.ExecContext(ctx, `
			INSERT INTO WebPushConfig(created_at, vapid_key_public, vapid_key_private)
			VALUES (?, ?, ?)`,
			sqliteTime{time.Now()}, config.VAPIDKeys.Public, config.VAPIDKeys.Private)
		if err != nil {
			return err
		}
		config.ID, err = res.LastInsertId()
		return err
	})
}

func (db *SqliteDB) ListWebPushSubscriptions(ctx context.Context, userID, networkID int64) ([]WebPushSubscription, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) ([]WebPushSubscription, error) {
		nullNetworkID := sql.NullInt64{
			Int64: networkID,
			Valid: networkID != 0,
		}

		rows, err := db.db.QueryContext(ctx, `
			SELECT id, endpoint, created_at, updated_at, key_auth, key_p256dh, key_vapid
			FROM WebPushSubscription
			WHERE user = ? AND network IS ?`, userID, nullNetworkID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var subs []WebPushSubscription
		for rows.Next() {
			var sub WebPushSubscription
			var createdAt, updatedAt sqliteTime
			if err := rows.Scan(&sub.ID, &sub.Endpoint, &createdAt, &updatedAt, &sub.Keys.Auth, &sub.Keys.P256DH, &sub.Keys.VAPID); err != nil {
				return nil, err
			}
			sub.CreatedAt = createdAt.Time
			sub.UpdatedAt = updatedAt.Time
			subs = append(subs, sub)
		}

		return subs, rows.Err()
	})
}

func (db *SqliteDB) StoreWebPushSubscription(ctx context.Context, userID, networkID int64, sub *WebPushSubscription) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		now := sqliteTime{time.Now()}
		if sub.ID != 0 {
			_, err := db.db.ExecContext(ctx, `
				UPDATE WebPushSubscription
				SET updated_at = ?, key_auth = ?, key_p256dh = ?,
					key_vapid = ?
				WHERE id = ?`,
				now, sub.Keys.Auth, sub.Keys.P256DH, sub.Keys.VAPID, sub.ID)
			return err
		}

		nullNetworkID := sql.NullInt64{
			Int64: networkID,
			Valid: networkID != 0,
		}
		res, err := db.db.ExecContext(ctx, `
			INSERT INTO
			WebPushSubscription(created_at, updated_at, user, network, endpoint,
				key_auth, key_p256dh, key_vapid)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			now, now, userID, nullNetworkID, sub.Endpoint,
			sub.Keys.Auth, sub.Keys.P256DH, sub.Keys.VAPID)
		if err != nil {
			return err
		}
		sub.ID, err = res.LastInsertId()
		return err
	})
}

func (db *SqliteDB) DeleteWebPushSubscription(ctx context.Context, id int64) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		_, err := db.db.ExecContext(ctx, "DELETE FROM WebPushSubscription WHERE id = ?", id)
		return err
	})
}

func (db *SqliteDB) GetMessageLastID(ctx context.Context, networkID int64, name string) (int64, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) (int64, error) {
		var msgID int64
		row := db.db.QueryRowContext(ctx, `
			SELECT m.id FROM Message AS m, MessageTarget AS t
			WHERE t.network = ? AND t.target = ? AND m.target = t.id
			ORDER BY m.time DESC LIMIT 1`,
			networkID, name)
		if err := row.Scan(&msgID); err != nil {
			if err == sql.ErrNoRows {
				return 0, nil
			}
			return 0, err
		}
		return msgID, nil
	})
}

func (db *SqliteDB) GetMessageTarget(ctx context.Context, networkID int64, target string) (*MessageTarget, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) (*MessageTarget, error) {
		mt := &MessageTarget{
			Target: target,
		}

		row := db.db.QueryRowContext(ctx, `
			SELECT id, pinned, muted, blocked FROM MessageTarget WHERE network = ? AND target = ?`,
			networkID, target)
		if err := row.Scan(&mt.ID, &mt.Pinned, &mt.Muted, &mt.Blocked); err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		return mt, nil
	})
}

func (db *SqliteDB) ListMessageTargets(ctx context.Context, networkID int64) ([]MessageTarget, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) ([]MessageTarget, error) {
		rows, err := db.db.QueryContext(ctx, `
			SELECT id, target, pinned, muted, blocked
			FROM MessageTarget
			WHERE network = ? AND (pinned OR muted OR blocked)`,
			networkID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var mts []MessageTarget
		for rows.Next() {
			var mt MessageTarget
			err := rows.Scan(&mt.ID, &mt.Target, &mt.Pinned, &mt.Muted, &mt.Blocked)
			if err != nil {
				return nil, err
			}
			mts = append(mts, mt)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}

		return mts, nil
	})
}

func (db *SqliteDB) StoreMessageTarget(ctx context.Context, networkID int64, mt *MessageTarget) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		if mt.ID != 0 {
			_, err := db.db.ExecContext(ctx, `
				UPDATE MessageTarget SET pinned = ?, muted = ?, blocked = ? WHERE id = ?`,
				mt.Pinned, mt.Muted, mt.Blocked, mt.ID)
			return err
		}

		res, err := db.db.ExecContext(ctx, `
			INSERT INTO
			MessageTarget(network, target, pinned, muted, blocked)
			VALUES (?, ?, ?, ?, ?)`,
			networkID, mt.Target, mt.Pinned, mt.Muted, mt.Blocked)
		if err != nil {
			return err
		}
		mt.ID, err = res.LastInsertId()
		return err
	})
}

func extractSqliteMessageFields(msg *irc.Message) (raw string, t time.Time, text, msgid sql.NullString, err error) {
	if tag, ok := msg.Tags["time"]; ok {
		t, err = time.Parse(xirc.ServerTimeLayout, tag)
		if err != nil {
			return "", time.Time{}, sql.NullString{}, sql.NullString{}, fmt.Errorf("failed to parse message time tag: %w", err)
		}
	} else {
		t = time.Now()
	}

	switch msg.Command {
	case "PRIVMSG", "NOTICE":
		if len(msg.Params) > 1 {
			text.Valid = true
			text.String = stripANSI(msg.Params[1])
		}
	}

	return msg.String(), t, text, toNullString(msg.Tags["msgid"]), nil
}

func (db *SqliteDB) StoreMessages(ctx context.Context, networkID int64, name string, msgs []*irc.Message) ([]int64, error) {
	if len(msgs) == 0 {
		return nil, nil
	}

	return withTimeoutValue(ctx, time.Duration(len(msgs))*sqliteQueryTimeout, func(ctx context.Context) ([]int64, error) {
		insertStmt, upsertStmt, selectStmt, err := db.ensureMessageStmts()
		if err != nil {
			return nil, err
		}

		if len(msgs) == 1 {
			raw, t, text, msgid, err := extractSqliteMessageFields(msgs[0])
			if err != nil {
				return nil, err
			}
			targetID, err := db.resolveMessageTargetID(ctx, networkID, name, upsertStmt, selectStmt)
			if err != nil {
				return nil, err
			}
			res, err := insertStmt.ExecContext(ctx, targetID, raw, sqliteTime{t}, msgs[0].Name, text, msgid)
			if err != nil {
				return nil, err
			}
			id, err := res.LastInsertId()
			if err != nil {
				return nil, err
			}
			return []int64{id}, nil
		}

		targetID, err := db.resolveMessageTargetID(ctx, networkID, name, upsertStmt, selectStmt)
		if err != nil {
			return nil, err
		}

		tx, err := db.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()

		txInsert := tx.StmtContext(ctx, insertStmt)
		defer txInsert.Close()

		ids := make([]int64, len(msgs))
		for i, msg := range msgs {
			raw, t, text, msgid, err := extractSqliteMessageFields(msg)
			if err != nil {
				return nil, err
			}

			res, err := txInsert.ExecContext(ctx, targetID, raw, sqliteTime{t}, msg.Name, text, msgid)
			if err != nil {
				return nil, err
			}
			ids[i], err = res.LastInsertId()
			if err != nil {
				return nil, err
			}
		}

		err = tx.Commit()
		return ids, err
	})
}

func (db *SqliteDB) ListMessageLastPerTarget(ctx context.Context, networkID int64, options *MessageOptions) ([]MessageTargetLast, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) ([]MessageTargetLast, error) {
		args := []any{networkID}
		query := `
			SELECT t.target, MAX(m.time) AS latest
			FROM MessageTarget AS t
			LEFT JOIN Message AS m ON m.target = t.id`
		if !options.Events {
			query += ` AND m.text IS NOT NULL`
		}
		query += `
			WHERE t.network = ?
			GROUP BY t.id`

		var having []string
		if !options.AfterTime.IsZero() {
			// compares time strings by lexicographical order
			having = append(having, `MAX(m.time) > ?`)
			args = append(args, sqliteTime{options.AfterTime})
		}
		if !options.BeforeTime.IsZero() {
			// compares time strings by lexicographical order
			having = append(having, `MAX(m.time) < ?`)
			args = append(args, sqliteTime{options.BeforeTime})
		}
		if len(having) > 0 {
			query += ` HAVING ` + strings.Join(having, ` AND `)
		}
		if options.TakeLast {
			query += ` ORDER BY latest DESC`
		} else {
			query += ` ORDER BY latest ASC`
		}
		query += ` LIMIT ?`
		args = append(args, options.Limit)

		rows, err := db.db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var l []MessageTargetLast
		for rows.Next() {
			var mt MessageTargetLast
			var ts sqliteTime
			if err := rows.Scan(&mt.Name, &ts); err != nil {
				return nil, err
			}

			mt.LatestMessage = ts.Time
			l = append(l, mt)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}

		if options.TakeLast {
			// We ordered by DESC to limit to the last lines.
			// Reverse the list to order by ASC these last lines.
			for i, j := 0, len(l)-1; i < j; i, j = i+1, j-1 {
				l[i], l[j] = l[j], l[i]
			}
		}

		return l, nil
	})
}

func (db *SqliteDB) ListMessages(ctx context.Context, networkID int64, name string, options *MessageOptions) ([]*irc.Message, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) ([]*irc.Message, error) {
		args := []any{networkID, name}
		query := `
			SELECT m.raw
			FROM Message AS m, MessageTarget AS t
			WHERE m.target = t.id AND t.network = ? AND t.target = ? `
		if options.AfterID > 0 {
			query += `AND m.id > ? `
			args = append(args, options.AfterID)
		}
		if !options.AfterTime.IsZero() {
			// compares time strings by lexicographical order
			query += `AND m.time > ? `
			args = append(args, sqliteTime{options.AfterTime})
		}
		if !options.BeforeTime.IsZero() {
			// compares time strings by lexicographical order
			query += `AND m.time < ? `
			args = append(args, sqliteTime{options.BeforeTime})
		}
		if options.Sender != "" {
			query += `AND m.sender = ? `
			args = append(args, options.Sender)
		}
		if options.Text != "" {
			query += `AND m.id IN (SELECT ROWID FROM MessageFTS WHERE MessageFTS MATCH ?) `
			args = append(args, quoteFTSQuery(options.Text))
		}
		if options.MsgID != "" {
			query += `AND m.msgid = ? `
			args = append(args, options.MsgID)
		}
		if !options.Events {
			query += `AND m.text IS NOT NULL `
		}
		if options.TakeLast {
			query += `ORDER BY m.time DESC `
		} else {
			query += `ORDER BY m.time ASC `
		}
		query += `LIMIT ?`
		args = append(args, options.Limit)

		rows, err := db.db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var l []*irc.Message
		for rows.Next() {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				return nil, err
			}

			msg, err := xirc.ParseMessage(raw)
			if err != nil {
				return nil, err
			}

			l = append(l, msg)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}

		if options.TakeLast {
			// We ordered by DESC to limit to the last lines.
			// Reverse the list to order by ASC these last lines.
			for i, j := 0, len(l)-1; i < j; i, j = i+1, j-1 {
				l[i], l[j] = l[j], l[i]
			}
		}

		return l, nil
	})
}

func (db *SqliteDB) DeleteMessagesBefore(ctx context.Context, before time.Time) error {
	return db.deleteMessagesBefore(ctx, before, deleteMessagesBatchSize)
}

func (db *SqliteDB) deleteMessagesBefore(ctx context.Context, before time.Time, batchSize int) error {
	const query = `DELETE FROM Message WHERE id IN (SELECT id FROM Message WHERE time < ? LIMIT ?)`
	return deleteMessagesBeforeBatched(ctx, db.db, query, sqliteTime{before}, batchSize)
}

var ftsQueryTokenEscaper = strings.NewReplacer(`"`, `""`)

func quoteFTSQuery(query string) string {
	// By default, FTS5 queries have a specific syntax, can include logical operators, ...
	// In order to mirror the behavior of the other stores, we quote the query so that the string is matched as is.
	// We could quote the whole string, e.g. `"foo baz"`, but then this would match the exact substring, and not the
	// presence of the two tokens `foo` and `baz` in the line, like in `foo bar baz`, which would be nice to have.
	// So, we need to quote each token, i.e. `"foo" "baz"`.
	// In order to quote each token, we must split on "separators", then quote each token with `"`.
	// The specification of a separator depends on the tokenizer used. We currently use the default tokenizer, which
	// specifies separators as anything that is not \pL, \pN, \p{Co} (see below).
	// We must additionally escape double quote characters in the tokens, with a simple replacer.

	// https://www.sqlite.org/fts5.html#fts5_strings
	// Within an FTS expression a string may be specified in one of two ways:
	// * By enclosing it in double quotes (").
	//   Within a string, any embedded double quote characters may be escaped SQL-style by adding a second double-quote
	//   character.
	// * As an FTS5 bareword [...] a string of one or more consecutive characters that are all [...].
	//   Strings that include any other characters must be quoted.
	// [...]
	// FTS5 features three built-in tokenizer modules [...]:
	// * The unicode61 tokenizer, based on the Unicode 6.1 standard. This is the default.
	// [...]
	// The unicode tokenizer classifies all unicode characters as either "separator" or "token" characters. [...]
	// All unicode characters assigned to a general category beginning with "L" or "N" (letters and numbers,
	// specifically) or to category "Co" ("other, private use") are considered tokens.
	// All other characters are separators.
	tokens := strings.FieldsFunc(query, func(r rune) bool {
		return !unicode.In(r, unicode.L, unicode.N, unicode.Co)
	})
	var sb strings.Builder
	for _, token := range tokens {
		if sb.Len() > 0 {
			sb.WriteRune(' ')
		}
		sb.WriteRune('"')
		ftsQueryTokenEscaper.WriteString(&sb, token)
		sb.WriteRune('"')
	}
	return sb.String()
}

func (db *SqliteDB) ListDebugTargets(ctx context.Context) ([]DebugTarget, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) ([]DebugTarget, error) {
		rows, err := db.db.QueryContext(ctx, `
			SELECT User.username, DebugTarget.network
			FROM DebugTarget, User
			WHERE DebugTarget.user = User.id
			ORDER BY User.username, DebugTarget.network`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var targets []DebugTarget
		for rows.Next() {
			var t DebugTarget
			if err := rows.Scan(&t.Username, &t.Network); err != nil {
				return nil, err
			}
			targets = append(targets, t)
		}
		return targets, rows.Err()
	})
}

func (db *SqliteDB) StoreDebugTarget(ctx context.Context, userID int64, network string) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		_, err := db.db.ExecContext(ctx, `
			INSERT INTO DebugTarget(user, network) VALUES (?, ?)
			ON CONFLICT DO NOTHING`, userID, network)
		return err
	})
}

func (db *SqliteDB) DeleteDebugTarget(ctx context.Context, userID int64, network string) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		_, err := db.db.ExecContext(ctx, `DELETE FROM DebugTarget WHERE user = ? AND network = ?`, userID, network)
		return err
	})
}

func (db *SqliteDB) ListPluginData(ctx context.Context, userID int64) ([]PluginData, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) ([]PluginData, error) {
		rows, err := db.db.QueryContext(ctx, `
			SELECT plugin, network, kind, key, value
			FROM PluginData
			WHERE user = ?
			ORDER BY plugin, network, kind, key`, userID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []PluginData
		for rows.Next() {
			var d PluginData
			if err := rows.Scan(&d.Plugin, &d.NetworkID, &d.Kind, &d.Key, &d.Value); err != nil {
				return nil, err
			}
			out = append(out, d)
		}
		return out, rows.Err()
	})
}

func (db *SqliteDB) StorePluginData(ctx context.Context, userID int64, d *PluginData) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		_, err := db.db.ExecContext(ctx, `
			INSERT INTO PluginData(user, plugin, network, kind, key, value)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(user, plugin, network, kind, key) DO UPDATE SET value = excluded.value`,
			userID, d.Plugin, d.NetworkID, d.Kind, d.Key, d.Value)
		return err
	})
}

func (db *SqliteDB) DeletePluginData(ctx context.Context, userID int64, d *PluginData) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		_, err := db.db.ExecContext(ctx, `
			DELETE FROM PluginData
			WHERE user = ? AND plugin = ? AND network = ? AND kind = ? AND key = ?`,
			userID, d.Plugin, d.NetworkID, d.Kind, d.Key)
		return err
	})
}

func (db *SqliteDB) ListServerPlugins(ctx context.Context) ([]ServerPlugin, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) ([]ServerPlugin, error) {
		return listServerPlugins(ctx, db.db)
	})
}
func (db *SqliteDB) StoreServerPlugin(ctx context.Context, p ServerPlugin) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		return storeServerPlugin(ctx, db.db, p)
	})
}
func (db *SqliteDB) DeleteServerPlugin(ctx context.Context, name string) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		_, err := db.db.ExecContext(ctx, "DELETE FROM server_plugin WHERE name = ?", name)
		return err
	})
}
func (db *SqliteDB) ListServerSettings(ctx context.Context) (map[string]string, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) (map[string]string, error) {
		return listServerSettings(ctx, db.db)
	})
}
func (db *SqliteDB) StoreServerSetting(ctx context.Context, key, value string) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		_, err := db.db.ExecContext(ctx, "INSERT INTO server_setting (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value", key, value)
		return err
	})
}
func (db *SqliteDB) DeleteServerSetting(ctx context.Context, key string) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		_, err := db.db.ExecContext(ctx, "DELETE FROM server_setting WHERE key = ?", key)
		return err
	})
}
func (db *SqliteDB) ListServerPluginData(ctx context.Context, plugin string) (map[string]string, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) (map[string]string, error) {
		return listServerPluginData(ctx, db.db, plugin)
	})
}
func (db *SqliteDB) StoreServerPluginData(ctx context.Context, plugin, key, value string) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		return storeServerPluginData(ctx, db.db, plugin, key, value)
	})
}
func (db *SqliteDB) DeleteServerPluginData(ctx context.Context, plugin, key string) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		return deleteServerPluginData(ctx, db.db, plugin, key)
	})
}
