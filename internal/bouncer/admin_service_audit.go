package bouncer

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

func (s *Server) auditCutoff(now time.Time) time.Time {
	retention := s.Config().AuditLogExpiry
	if retention == 0 {
		retention = 90 * 24 * time.Hour
	}
	return now.Add(-retention)
}

func (s *Server) pruneAudit() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := s.db.PruneAudit(ctx, s.auditCutoff(time.Now())); err != nil {
		s.Logger.Error("failed to expire administrative audit entries", "err", err)
	}
}

func (s *adminService) ListAudit(ctx context.Context, limit int) ([]adminapi.AuditEntry, error) {
	if limit == 0 {
		limit = adminapi.DefaultAuditLimit
	}
	if limit < 0 || limit > adminapi.MaxAuditLimit {
		return nil, adminapi.InvalidError("audit limit must be between 1 and 1000")
	}
	return s.srv.db.ListAudit(ctx, limit, s.srv.auditCutoff(time.Now()))
}

func (s *adminService) RecordAuditDenial(ctx context.Context, action string) {
	s.recordAudit(ctx, action, "", adminapi.ErrForbidden)
}

func (s *adminService) recordAudit(ctx context.Context, action, target string, err error) {
	outcome := "success"
	if err != nil {
		if !errors.Is(err, adminapi.ErrForbidden) {
			return
		}
		outcome = "denied"
	}
	actor := adminapi.AuditActorFromContext(ctx)
	if actor.Surface == "" {
		actor = adminapi.AuditActor{Surface: "internal", Name: "system"}
		if s.selfDC != nil {
			actor = adminapi.AuditActor{Surface: "irc", Name: s.selfDC.username}
		} else if s.self != nil {
			actor = adminapi.AuditActor{Surface: "irc", Name: s.self.Username}
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := s.srv.db.AppendAudit(ctx, adminapi.AuditEntry{
		Time: time.Now().UTC(), Surface: actor.Surface, Actor: actor.Name,
		Action: action, Target: target, Outcome: outcome,
	}); err != nil {
		s.logger().Error("failed to write administrative audit entry", "action", action, "err", err)
	}
}

func auditNetwork(username string, id int64) string {
	return fmt.Sprintf("%s/network/%d", username, id)
}
