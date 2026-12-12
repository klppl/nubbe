package bouncer

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/msgstore"
)

func (s *adminService) RegisterBrowserSessions(store adminapi.BrowserSessions) {
	s.srv.browserSessions.RegisterBrowserSessions(store)
}

func (s *adminService) ListSessions(ctx context.Context, username string) ([]adminapi.AccountSession, error) {
	return s.accountSessions(ctx, username, "", false)
}

func (s *adminService) RevokeSessions(ctx context.Context, username, id string) (int, error) {
	if id == "" {
		return 0, adminapi.InvalidError("session ID is required")
	}
	sessions, err := s.accountSessions(ctx, username, id, true)
	if err == nil && len(sessions) == 0 && id != "all" {
		err = adminapi.SessionNotFound(id)
	}
	return len(sessions), err
}

func (s *adminService) accountSessions(ctx context.Context, username, id string, revoke bool) ([]adminapi.AccountSession, error) {
	record, identity, err := s.readSessionIdentity(ctx, username, false)
	if err != nil {
		return nil, err
	}
	sessions := make([]adminapi.AccountSession, 0)
	if u := s.lookupUser(username); u != nil && (id == "" || id == "all" || strings.HasPrefix(id, "irc-")) {
		irc, err := adminCall(ctx, s, u, func(ctx context.Context, u *user) ([]adminapi.AccountSession, error) {
			if u.HistoryID != record.HistoryID {
				return nil, adminapi.ErrNotFound
			}
			var items []adminapi.AccountSession
			for _, dc := range u.downstreamConns {
				publicID := "irc-" + strconv.FormatUint(dc.id, 10)
				if dc.isClosed() || (id != "" && id != "all" && id != publicID) {
					continue
				}
				ip, _, _ := net.SplitHostPort(dc.conn.RemoteAddr().String())
				items = append(items, adminapi.AccountSession{
					ID: publicID, Kind: "irc", ClientName: dc.clientName, IP: ip, Since: dc.connectedAt,
					AppPasswordID: dc.appPassword.ID, AppPasswordName: dc.appPassword.Name,
				})
				if revoke {
					dc.Close()
				}
			}
			return items, nil
		})
		if err != nil && !errors.Is(err, errUserNotRunning) {
			return nil, err
		}
		sessions = append(sessions, irc...)
	}
	sessions = append(sessions, s.srv.browserSessions.Sessions(identity, username, id, revoke)...)
	return sessions, nil
}

func (s *adminService) readSessionIdentity(ctx context.Context, username string, begin bool) (*database.User, adminapi.SessionIdentity, error) {
	s.srv.sessionMu.Lock()
	defer s.srv.sessionMu.Unlock()
	record, err := s.getUserRecord(ctx, username)
	if err != nil {
		return nil, adminapi.SessionIdentity{}, err
	}
	if !record.Enabled {
		return record, adminapi.SessionIdentity{}, nil
	}
	generation := s.srv.sessionAccounts[record.ID]
	if generation == 0 && begin {
		if s.srv.sessionAccounts == nil {
			s.srv.sessionAccounts = make(map[int64]uint64)
		}
		s.srv.sessionGeneration++
		generation = s.srv.sessionGeneration
		s.srv.sessionAccounts[record.ID] = generation
	}
	if generation == 0 {
		return record, adminapi.SessionIdentity{}, nil
	}
	return record, adminapi.SessionIdentity{
		AccountID:      record.ID,
		Generation:     generation,
		PasswordDigest: sha256.Sum256([]byte(record.Password)),
	}, nil
}

func (s *Server) persistUserUpdate(ctx context.Context, id int64, update database.UserUpdate) error {
	revoke := update.Password != nil || (update.Enabled != nil && !*update.Enabled)
	removesAdmin := (update.Admin != nil && !*update.Admin) || (update.Enabled != nil && !*update.Enabled)
	if revoke || removesAdmin {
		s.sessionMu.Lock()
		defer s.sessionMu.Unlock()
	}
	if removesAdmin {
		if err := s.checkNotLastAdmin(ctx, id); err != nil {
			return err
		}
	}
	if err := s.db.UpdateUser(ctx, id, update); err != nil {
		return err
	}
	if revoke {
		delete(s.sessionAccounts, id)
	}
	return nil
}

func (s *Server) deleteUserRecord(ctx context.Context, id int64, historyID string) error {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	config := s.Config().MsgStore
	restore := func() error { return nil }
	if config.Driver == msgstore.DriverFS {
		var err error
		restore, err = msgstore.QuarantineUserHistory(config.Source, historyID)
		if err != nil {
			return fmt.Errorf("failed to quarantine filesystem history: %w", err)
		}
	}
	if err := s.db.DeleteUser(ctx, id); err != nil {
		if restoreErr := restore(); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("failed to restore filesystem history: %w", restoreErr))
		}
		return err
	}
	delete(s.sessionAccounts, id)
	return nil
}

// Reserve the deletion before waiting for a user goroutine to stop. Competing
// removals cannot count this user as an available admin while deletion is in
// progress. Holding sessionMu while waiting for an actor could deadlock it.
func (s *Server) reserveUserDeletion(ctx context.Context, id int64) (func(), error) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if _, ok := s.deletingUsers[id]; ok {
		return nil, adminapi.InvalidError("user deletion is already in progress")
	}
	if err := s.checkNotLastAdmin(ctx, id); err != nil {
		return nil, err
	}
	if s.deletingUsers == nil {
		s.deletingUsers = make(map[int64]struct{})
	}
	s.deletingUsers[id] = struct{}{}
	return func() {
		s.sessionMu.Lock()
		defer s.sessionMu.Unlock()
		delete(s.deletingUsers, id)
	}, nil
}

// checkNotLastAdmin refuses to demote, disable or delete id if it is
// the only enabled administrator available. The caller holds sessionMu.
func (s *Server) checkNotLastAdmin(ctx context.Context, id int64) error {
	users, err := s.db.ListUsers(ctx)
	if err != nil {
		return fmt.Errorf("failed to list users: %w", err)
	}
	targetIsAdmin := false
	admins := 0
	for _, u := range users {
		if _, deleting := s.deletingUsers[u.ID]; deleting || !u.Admin || !u.Enabled {
			continue
		}
		admins++
		if u.ID == id {
			targetIsAdmin = true
		}
	}
	if targetIsAdmin && admins <= 1 {
		return adminapi.InvalidError("cannot demote, disable or delete the last enabled administrator")
	}
	return nil
}
