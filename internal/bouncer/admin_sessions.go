package bouncer

import (
	"context"
	"crypto/sha256"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
)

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
	if revoke {
		s.sessionMu.Lock()
		defer s.sessionMu.Unlock()
	}
	if err := s.db.UpdateUser(ctx, id, update); err != nil {
		return err
	}
	if revoke {
		delete(s.sessionAccounts, id)
	}
	return nil
}

func (s *Server) deleteUserRecord(ctx context.Context, id int64) error {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if err := s.db.DeleteUser(ctx, id); err != nil {
		return err
	}
	delete(s.sessionAccounts, id)
	return nil
}
