package bouncer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/totp"
)

var _ adminapi.BrowserTwoFactor = (*adminService)(nil)

func (s *adminService) BrowserTOTPEnabled(ctx context.Context, username string) (bool, error) {
	user, err := s.getUserRecord(ctx, username)
	if err != nil {
		return false, err
	}
	_, err = s.srv.db.BrowserTOTP().GetBrowserTOTP(ctx, user.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// checkTOTPSession validates the credential generation while sessionMu is
// held. Enrollment, verification and reset serialize with password changes.
func (s *adminService) checkTOTPSession(ctx context.Context, user adminapi.User) error {
	record, err := s.getUserRecord(ctx, user.Username)
	if err != nil {
		if errors.Is(err, adminapi.ErrNotFound) {
			return adminapi.ErrUnauthorized
		}
		return err
	}
	identity := user.Session
	if !record.Enabled || identity.AccountID != record.ID || identity.Generation == 0 ||
		identity.Generation != s.srv.sessionAccounts[record.ID] || identity.PasswordDigest != sha256.Sum256([]byte(record.Password)) {
		return adminapi.ErrUnauthorized
	}
	return nil
}

func (s *adminService) VerifyBrowserTOTP(ctx context.Context, user adminapi.User, code string) error {
	s.srv.sessionMu.Lock()
	defer s.srv.sessionMu.Unlock()
	if err := s.checkTOTPSession(ctx, user); err != nil {
		return err
	}
	db := s.srv.db.BrowserTOTP()
	id := user.Session.AccountID
	record, err := db.GetBrowserTOTP(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	updated := record
	code = strings.TrimSpace(code)
	if counter, ok := totp.Verify(record.Secret, code, time.Now(), record.LastCounter); ok {
		updated.LastCounter = counter
	} else {
		hashes := strings.Fields(record.RecoveryHashes)
		hash := recoveryHash(code)
		index := slices.IndexFunc(hashes, func(value string) bool {
			return subtle.ConstantTimeCompare([]byte(value), []byte(hash)) == 1
		})
		if index < 0 {
			return adminapi.ErrUnauthorized
		}
		updated.RecoveryHashes = strings.Join(slices.Delete(hashes, index, index+1), " ")
	}
	changed, err := db.UpdateBrowserTOTP(ctx, id, record, updated)
	if err != nil {
		return err
	}
	if !changed {
		return adminapi.ErrUnauthorized
	}
	return nil
}

func (s *adminService) EnableBrowserTOTP(ctx context.Context, user adminapi.User, secret, code string) (_ []string, auditErr error) {
	defer func() { s.recordAudit(ctx, "credentials.browser-totp.enable", user.Username, auditErr) }()
	counter, ok := totp.Verify(secret, strings.TrimSpace(code), time.Now(), -1)
	if !ok {
		return nil, adminapi.InvalidError("invalid authenticator code")
	}

	codes := make([]string, 10)
	hashes := make([]string, len(codes))
	encoder := base32.StdEncoding.WithPadding(base32.NoPadding)
	for i := range codes {
		var random [10]byte
		if _, err := rand.Read(random[:]); err != nil {
			return nil, err
		}
		text := encoder.EncodeToString(random[:])
		codes[i] = text[:4] + "-" + text[4:8] + "-" + text[8:12] + "-" + text[12:]
		hashes[i] = recoveryHash(codes[i])
	}

	s.srv.sessionMu.Lock()
	defer s.srv.sessionMu.Unlock()
	if err := s.checkTOTPSession(ctx, user); err != nil {
		return nil, err
	}
	id := user.Session.AccountID
	created, err := s.srv.db.BrowserTOTP().CreateBrowserTOTP(ctx, id, database.BrowserTOTP{
		Secret: secret, LastCounter: counter, RecoveryHashes: strings.Join(hashes, " "),
	})
	if err != nil {
		return nil, err
	}
	if !created {
		return nil, adminapi.InvalidError("two-factor authentication is already enabled")
	}
	delete(s.srv.sessionAccounts, id)
	return codes, nil
}

func (s *adminService) ResetBrowserTOTP(ctx context.Context, username string) (auditErr error) {
	defer func() { s.recordAudit(ctx, "credentials.browser-totp.reset", username, auditErr) }()
	s.srv.sessionMu.Lock()
	defer s.srv.sessionMu.Unlock()
	user, err := s.getUserRecord(ctx, username)
	if err != nil {
		return err
	}
	changed, err := s.srv.db.BrowserTOTP().DeleteBrowserTOTP(ctx, user.ID)
	if err != nil {
		return err
	}
	if !changed {
		return adminapi.InvalidError("two-factor authentication is already disabled")
	}
	delete(s.srv.sessionAccounts, user.ID)
	return nil
}

func recoveryHash(code string) string {
	digest := sha256.Sum256([]byte(strings.ToUpper(strings.ReplaceAll(code, "-", ""))))
	return hex.EncodeToString(digest[:])
}
