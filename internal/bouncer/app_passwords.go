package bouncer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/klppl/nubbe/adminapi"
)

const appPasswordPrefix = "nubbe-app-"

func appPasswordDigest(password string) string {
	digest := sha256.Sum256([]byte(password))
	return hex.EncodeToString(digest[:])
}

func (s *Server) lookupAppPassword(ctx context.Context, username, password string) (adminapi.AppPassword, error) {
	var app adminapi.AppPassword
	raw, ok := strings.CutPrefix(password, appPasswordPrefix)
	if !ok || len(raw) != base64.RawURLEncoding.EncodedLen(32) {
		return app, nil
	}
	id, name, err := s.db.AppPasswords().Lookup(ctx, username, appPasswordDigest(password))
	if errors.Is(err, sql.ErrNoRows) {
		return app, nil
	}
	app.ID, app.Name = id, name
	return app, err
}

func (s *Server) authenticateDownstreamPlain(ctx context.Context, username, password string) (adminapi.AppPassword, error) {
	auth := s.Config().Auth.Plain
	if auth == nil {
		return adminapi.AppPassword{}, adminapi.ErrUnauthorized
	}
	app, err := s.lookupAppPassword(ctx, username, password)
	if err != nil || app.ID != "" {
		return app, err
	}
	return app, auth.AuthPlain(ctx, s.db, username, password)
}

// AuthenticateAppPassword is used by the Unix API as an alternative to
// account-password verification. App passwords never mint browser sessions.
func (s *adminService) AuthenticateAppPassword(ctx context.Context, username, password string) (*adminapi.User, error) {
	if s.srv.Config().Auth.Plain == nil {
		return nil, adminapi.ErrUnauthorized
	}
	app, err := s.srv.lookupAppPassword(ctx, username, password)
	if err != nil {
		return nil, err
	}
	if app.ID == "" {
		return nil, adminapi.ErrUnauthorized
	}
	user, err := s.getUserRecord(ctx, username)
	if err != nil || !user.Enabled {
		return nil, adminapi.ErrUnauthorized
	}
	result := userFromRecord(user)
	result.Admin = false
	return &result, nil
}

func (s *adminService) ListAppPasswords(ctx context.Context, username string) ([]adminapi.AppPassword, error) {
	user, err := s.getUserRecord(ctx, username)
	if err != nil {
		return nil, err
	}
	return s.srv.db.AppPasswords().List(ctx, user.ID)
}

func (s *adminService) CreateAppPassword(ctx context.Context, username, name string) (created adminapi.CreatedAppPassword, auditErr error) {
	defer func() { s.recordAudit(ctx, "credentials.app-password.create", username, auditErr) }()
	if s.selfDC != nil && s.selfDC.appPassword.ID != "" {
		return created, adminapi.ErrForbidden
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 || strings.ContainsFunc(name, unicode.IsControl) {
		return created, adminapi.InvalidError("device name must be 1–80 bytes without control characters")
	}
	user, err := s.getUserRecord(ctx, username)
	if err != nil {
		return created, err
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return created, err
	}
	token := appPasswordPrefix + base64.RawURLEncoding.EncodeToString(random[:])
	digest := appPasswordDigest(token)
	app := adminapi.AppPassword{ID: digest[:24], Name: name, CreatedAt: time.Now().UTC()}
	ok, err := s.srv.db.AppPasswords().Create(ctx, user.ID, app, digest)
	if err != nil {
		return created, err
	}
	if !ok {
		return created, adminapi.InvalidError("an app password already uses this device name")
	}
	return adminapi.CreatedAppPassword{AppPassword: app, Password: token}, nil
}

func (s *adminService) RevokeAppPassword(ctx context.Context, username, id string) (auditErr error) {
	defer func() { s.recordAudit(ctx, "credentials.app-password.revoke", username, auditErr) }()
	record, err := s.getUserRecord(ctx, username)
	if err != nil {
		return err
	}
	revoke := func(ctx context.Context) error {
		deleted, err := s.srv.db.AppPasswords().Delete(ctx, record.ID, id)
		if err == nil && !deleted {
			return adminapi.ErrNotFound
		}
		return err
	}
	if u := s.lookupUser(username); u != nil {
		_, err := adminCall(ctx, s, u, func(ctx context.Context, u *user) (struct{}, error) {
			if err := revoke(ctx); err != nil {
				return struct{}{}, err
			}
			for _, dc := range u.downstreamConns {
				if dc.appPassword.ID == id {
					dc.Close()
				}
			}
			return struct{}{}, nil
		})
		if !errors.Is(err, errUserNotRunning) {
			return err
		}
	}
	return revoke(ctx)
}
