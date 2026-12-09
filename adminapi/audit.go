package adminapi

import (
	"context"
	"time"
)

// AuditActor identifies the authenticated caller at the transport boundary.
type AuditActor struct {
	Surface string
	Name    string
}

type auditActorKey struct{}

func WithAuditActor(ctx context.Context, actor AuditActor) context.Context {
	return context.WithValue(ctx, auditActorKey{}, actor)
}

func AuditActorFromContext(ctx context.Context) AuditActor {
	actor, _ := ctx.Value(auditActorKey{}).(AuditActor)
	return actor
}

type AuditEntry struct {
	ID      int64     `json:"id"`
	Time    time.Time `json:"time"`
	Surface string    `json:"surface"`
	Actor   string    `json:"actor"`
	Action  string    `json:"action"`
	Target  string    `json:"target"`
	Outcome string    `json:"outcome"`
}

const DefaultAuditLimit = 100
const MaxAuditLimit = 1000

type AuditService interface {
	ListAudit(ctx context.Context, limit int) ([]AuditEntry, error)
}
