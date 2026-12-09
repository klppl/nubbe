package adminapi

import (
	"context"
	"time"
)

type AppPassword struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type CreatedAppPassword struct {
	AppPassword
	Password string `json:"password"`
}

type AppPasswordService interface {
	ListAppPasswords(context.Context, string) ([]AppPassword, error)
	CreateAppPassword(ctx context.Context, username, name string) (CreatedAppPassword, error)
	RevokeAppPassword(ctx context.Context, username, id string) error
}
