package adminapi

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

type AccountSession struct {
	ID              string    `json:"id"`
	Kind            string    `json:"kind"`
	AppPasswordID   string    `json:"app_password_id,omitempty"`
	AppPasswordName string    `json:"app_password_name,omitempty"`
	ClientName      string    `json:"client_name,omitempty"`
	IP              string    `json:"ip,omitempty"`
	Since           time.Time `json:"since"`
}

// SessionService is shared by the administrative transports.
type SessionService interface {
	ListSessions(context.Context, string) ([]AccountSession, error)
	// RevokeSessions revokes a listed session ID, or all sessions for id "all".
	RevokeSessions(ctx context.Context, username, id string) (int, error)
}

// BrowserSessions lets a web listener expose session metadata and revocation
// without sharing cookies or CSRF tokens with the administration service.
type BrowserSessions interface {
	BrowserSessions(SessionIdentity, string, string, bool) []AccountSession
}

type BrowserSessionRegistry struct {
	mu     sync.RWMutex
	stores []BrowserSessions
}

func (r *BrowserSessionRegistry) RegisterBrowserSessions(store BrowserSessions) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stores = append(r.stores, store)
}

func (r *BrowserSessionRegistry) Sessions(identity SessionIdentity, username, id string, revoke bool) []AccountSession {
	if identity.Generation == 0 {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var sessions []AccountSession
	for _, store := range r.stores {
		sessions = append(sessions, store.BrowserSessions(identity, username, id, revoke)...)
	}
	slices.SortFunc(sessions, func(a, b AccountSession) int { return strings.Compare(a.ID, b.ID) })
	return sessions
}

func SessionNotFound(id string) error {
	return fmt.Errorf("session %q: %w", id, ErrNotFound)
}

func CheckRevokeOnPasswordChange(p UserParams) error {
	if p.RevokeAllSessions && p.Password == nil && !p.DisablePassword {
		return InvalidError("revoke-all-sessions requires a password change")
	}
	return nil
}

// RevokeBrowserSessions supports services that have no IRC connections.
func (r *BrowserSessionRegistry) RevokeBrowserSessions(ctx context.Context, svc Service, username, id string) (int, error) {
	user, err := svc.GetUser(ctx, username)
	if err != nil {
		return 0, err
	}
	count := len(r.Sessions(user.Session, username, id, true))
	if count == 0 && id != "all" {
		return 0, SessionNotFound(id)
	}
	return count, nil
}
