package bouncer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// loadDebugTargets restores the per-user debug logging targets saved with
// "server debug on <user> [network]" so they survive restarts.
func (s *Server) loadDebugTargets(ctx context.Context) error {
	if s.Logging == nil {
		return nil
	}
	targets, err := s.db.ListDebugTargets(ctx)
	if err != nil {
		return fmt.Errorf("failed to load debug targets: %w", err)
	}
	for _, t := range targets {
		s.Logging.EnableDebug(t.Username, t.Network)
	}
	if len(targets) > 0 {
		s.Logger.Info("restored debug logging targets", "count", len(targets))
	}
	return nil
}

// setDebugTarget enables or disables debug logging for a user (and
// optionally one of its networks) and persists the change. It reports whether
// the in-memory state changed.
func (s *Server) setDebugTarget(ctx context.Context, username, network string, enabled bool) (bool, error) {
	s.debugTargetMu.Lock()
	defer s.debugTargetMu.Unlock()
	record, err := s.db.GetUser(ctx, username)
	if errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("unknown user %q", username)
	} else if err != nil {
		return false, fmt.Errorf("failed to get user: %w", err)
	}

	if enabled {
		if err := s.db.StoreDebugTarget(ctx, record.ID, network); err != nil {
			return false, fmt.Errorf("failed to save debug target: %w", err)
		}
		return s.Logging.EnableDebug(username, network), nil
	}
	if err := s.db.DeleteDebugTarget(ctx, record.ID, network); err != nil {
		return false, fmt.Errorf("failed to delete debug target: %w", err)
	}
	return s.Logging.DisableDebug(username, network), nil
}

// renameDebugTarget moves a network debug target along when the network's
// name changes, since targets match on the network name in log records.
// Failures are logged, not returned: the rename itself already succeeded.
func (s *Server) renameDebugTarget(ctx context.Context, u *user, oldName, newName string) {
	s.debugTargetMu.Lock()
	defer s.debugTargetMu.Unlock()
	if s.Logging == nil || !s.Logging.DisableDebug(u.Username, oldName) {
		return
	}
	s.Logging.EnableDebug(u.Username, newName)
	if err := s.db.DeleteDebugTarget(ctx, u.ID, oldName); err != nil {
		s.Logger.Error("failed to delete renamed debug target", "user", u.Username, "network", oldName, "err", err)
	}
	if err := s.db.StoreDebugTarget(ctx, u.ID, newName); err != nil {
		s.Logger.Error("failed to save renamed debug target", "user", u.Username, "network", newName, "err", err)
	}
	s.Logger.Info("moved debug logging target to renamed network", "user", u.Username, "old_network", oldName, "network", newName)
}

// forgetDebugTargets drops the in-memory debug targets of a deleted user.
// The database rows are removed together with the user.
func (s *Server) forgetDebugTargets(username string) {
	if s.Logging == nil {
		return
	}
	for _, t := range s.Logging.DebugTargets() {
		if t.User == username {
			s.Logging.DisableDebug(t.User, t.Network)
		}
	}
}

func (s *Server) deleteNetworkWithDebugTarget(ctx context.Context, u *user, network *network) error {
	s.debugTargetMu.Lock()
	defer s.debugTargetMu.Unlock()
	if err := s.db.DeleteNetwork(ctx, network.ID); err != nil {
		return err
	}
	if s.Logging != nil {
		s.Logging.DisableDebug(u.Username, network.GetName())
	}
	return nil
}
