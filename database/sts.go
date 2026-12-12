package database

import (
	"context"
	"database/sql"
	"time"
)

// STSPolicy is an IRCv3 Strict Transport Security policy received from an
// IRC server over TLS: until ExpiresAt, plain-text connections to Host are
// made over TLS on Port instead. It lives in its own Network columns, outside
// Network, because only the upstream connection code uses it.
type STSPolicy struct {
	Host      string
	Port      int
	ExpiresAt time.Time
}

// Active reports whether the policy applies to host at time now.
func (p *STSPolicy) Active(host string, now time.Time) bool {
	return p != nil && p.Port > 0 && p.Host != "" && p.Host == host && now.Before(p.ExpiresAt)
}

func (db *SqliteDB) GetNetworkSTS(ctx context.Context, networkID int64) (*STSPolicy, error) {
	return withTimeoutValue(ctx, sqliteQueryTimeout, func(ctx context.Context) (*STSPolicy, error) {
		var host sql.NullString
		var port sql.NullInt64
		var expires sqliteTime
		err := db.db.QueryRowContext(ctx, `SELECT sts_host, sts_port, sts_expires_at
			FROM Network WHERE id = ?`, networkID).Scan(&host, &port, &expires)
		if err != nil {
			return nil, err
		}
		return stsPolicyFromColumns(host, port, expires.Time), nil
	})
}

func (db *SqliteDB) StoreNetworkSTS(ctx context.Context, networkID int64, policy *STSPolicy) error {
	return withTimeout(ctx, sqliteQueryTimeout, func(ctx context.Context) error {
		host, port, expires := stsPolicyColumns(policy)
		res, err := db.db.ExecContext(ctx, `UPDATE Network
			SET sts_host = ?, sts_port = ?, sts_expires_at = ? WHERE id = ?`,
			host, port, sqliteTime{expires}, networkID)
		return checkPendingCertUpdate(res, err)
	})
}

func (db *PostgresDB) GetNetworkSTS(ctx context.Context, networkID int64) (*STSPolicy, error) {
	return withTimeoutValue(ctx, postgresQueryTimeout, func(ctx context.Context) (*STSPolicy, error) {
		var host sql.NullString
		var port sql.NullInt64
		var expires sql.NullTime
		err := db.db.QueryRowContext(ctx, `SELECT sts_host, sts_port, sts_expires_at
			FROM "Network" WHERE id = $1`, networkID).Scan(&host, &port, &expires)
		if err != nil {
			return nil, err
		}
		return stsPolicyFromColumns(host, port, expires.Time), nil
	})
}

func (db *PostgresDB) StoreNetworkSTS(ctx context.Context, networkID int64, policy *STSPolicy) error {
	return withTimeout(ctx, postgresQueryTimeout, func(ctx context.Context) error {
		host, port, expires := stsPolicyColumns(policy)
		var expiresAt sql.NullTime
		if !expires.IsZero() {
			expiresAt = sql.NullTime{Time: expires, Valid: true}
		}
		res, err := db.db.ExecContext(ctx, `UPDATE "Network"
			SET sts_host = $1, sts_port = $2, sts_expires_at = $3 WHERE id = $4`,
			host, port, expiresAt, networkID)
		return checkPendingCertUpdate(res, err)
	})
}

func stsPolicyColumns(p *STSPolicy) (sql.NullString, sql.NullInt64, time.Time) {
	if p == nil {
		return sql.NullString{}, sql.NullInt64{}, time.Time{}
	}
	return sql.NullString{String: p.Host, Valid: true}, sql.NullInt64{Int64: int64(p.Port), Valid: true}, p.ExpiresAt
}

func stsPolicyFromColumns(host sql.NullString, port sql.NullInt64, expires time.Time) *STSPolicy {
	if !host.Valid || !port.Valid {
		return nil
	}
	return &STSPolicy{Host: host.String, Port: int(port.Int64), ExpiresAt: expires}
}
