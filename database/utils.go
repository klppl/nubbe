package database

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

func withTimeout(ctx context.Context, d time.Duration, fn func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	return fn(ctx)
}

func withTimeoutValue[T any](ctx context.Context, d time.Duration, fn func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	return fn(ctx)
}

type rowScanner interface {
	Scan(dest ...any) error
}

const userSelectColumns = `id, history_id, username, password, admin, nick, realname, enabled,
	downstream_interacted_at, max_networks, away_message, away_delay, away_nick, buffextras, created_at`

func scanUser[DT, CT any](s rowScanner, downstream *DT, created *CT, asDownstream func(*DT) time.Time, asCreated func(*CT) time.Time) (User, error) {
	var user User
	var password, nick, realname, awayMessage, awayNick sql.NullString
	err := s.Scan(
		&user.ID, &user.HistoryID, &user.Username, &password, &user.Admin,
		&nick, &realname, &user.Enabled, downstream, &user.MaxNetworks,
		&awayMessage, &user.AwayDelay, &awayNick, &user.Buffextras, created,
	)
	if err != nil {
		return User{}, err
	}
	user.Password = password.String
	user.Nick = nick.String
	user.Realname = realname.String
	user.AwayMessage = awayMessage.String
	user.AwayNick = awayNick.String
	user.DownstreamInteractedAt = asDownstream(downstream)
	user.CreatedAt = asCreated(created)
	return user, nil
}

const networkSelectColumns = `id, history_id, name, addr, nick, username, realname, certfp, pass,
	connect_commands, sasl_mechanism, sasl_plain_username, sasl_plain_password,
	sasl_external_cert, sasl_external_key, auto_away, enabled,
	tls_insecure_skip_verify, proxy, away_message, away_delay, away_nick, buffextras`

func scanNetwork(s rowScanner) (Network, error) {
	var net Network
	var name, nick, username, realname, certfp, pass, connectCommands sql.NullString
	var saslMechanism, saslPlainUsername, saslPlainPassword, proxy sql.NullString
	var awayMessage, awayNick sql.NullString
	var buffextras sql.NullBool
	err := s.Scan(
		&net.ID, &net.HistoryID, &name, &net.Addr, &nick, &username, &realname, &certfp,
		&pass, &connectCommands, &saslMechanism, &saslPlainUsername, &saslPlainPassword,
		&net.SASL.External.CertBlob, &net.SASL.External.PrivKeyBlob, &net.AutoAway, &net.Enabled,
		&net.TLSInsecureSkipVerify, &proxy, &awayMessage, &net.AwayDelay, &awayNick, &buffextras,
	)
	if err != nil {
		return Network{}, err
	}
	net.Name = name.String
	net.Nick = nick.String
	net.Username = username.String
	net.Realname = realname.String
	net.CertFP = certfp.String
	net.Pass = pass.String
	net.Proxy = proxy.String
	net.AwayMessage = awayMessage.String
	net.AwayNick = awayNick.String
	if buffextras.Valid {
		v := buffextras.Bool
		net.Buffextras = &v
	}
	if connectCommands.Valid {
		net.ConnectCommands = strings.Split(connectCommands.String, "\r\n")
	}
	net.SASL.Mechanism = saslMechanism.String
	net.SASL.Plain.Username = saslPlainUsername.String
	net.SASL.Plain.Password = saslPlainPassword.String
	return net, nil
}

const deleteMessagesBatchSize = 5000

func deleteMessagesBeforeBatched(ctx context.Context, db *sql.DB, query string, before any, batchSize int) error {
	if batchSize <= 0 {
		batchSize = deleteMessagesBatchSize
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		res, err := db.ExecContext(ctx, query, before, batchSize)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n < int64(batchSize) {
			return nil
		}
	}
}

func startsHexColor(s string) bool {
	if len(s) < 6 {
		return false
	}
	for _, r := range s[:6] {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		case r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}

func stripANSI(s string) string {
	if !strings.ContainsAny(s, "\x02\x1D\x1F\x1E\x11\x16\x0F\x03\x04") {
		// Fast case: no formatting
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		b := s[i]
		switch b {
		case '\x02', '\x1D', '\x1F', '\x1E', '\x11', '\x16', '\x0F':
		case '\x03':
			if len(s) <= i+1 || s[i+1] < '0' || s[i+1] > '9' {
				break
			}
			i++
			if len(s) > i+1 && s[i+1] >= '0' && s[i+1] <= '9' {
				i++
			}
			if len(s) > i+2 && s[i+1] == ',' && s[i+2] >= '0' && s[i+2] <= '9' {
				i += 2
				if len(s) > i+1 && s[i+1] >= '0' && s[i+1] <= '9' {
					i++
				}
			}
		case '\x04':
			if !startsHexColor(s[i+1:]) {
				break
			}
			i += 6
			if len(s) > i+1 && s[i+1] == ',' && startsHexColor(s[i+2:]) {
				i += 7
			}
		default:
			sb.WriteByte(b)
		}
	}
	return sb.String()
}
