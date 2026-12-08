package auth

import (
	"context"
	"fmt"

	"github.com/klppl/nubbe/database"
)

type internal struct{}

func NewInternal() *Authenticator {
	return &Authenticator{
		Plain: internal{},
	}
}

func (internal) AuthPlain(ctx context.Context, db database.Database, username, password string) error {
	u, err := db.GetUser(ctx, username)
	if err != nil {
		return newInvalidCredentialsError(fmt.Errorf("user not found: %w", err))
	}

	oldHash := u.Password
	upgraded, err := u.CheckPassword(password)
	if err != nil {
		return newInvalidCredentialsError(err)
	}

	if upgraded {
		swapped, err := db.CompareAndSwapUserPassword(ctx, u.ID, oldHash, u.Password)
		if err != nil {
			return err
		}
		if !swapped {
			return newInvalidCredentialsError(fmt.Errorf("password changed during authentication"))
		}
	}

	return nil
}
