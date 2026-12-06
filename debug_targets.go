package nubbe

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
