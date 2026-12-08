package webadmin

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"sync"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

const tokenBytes = 32

type session struct {
	ID        string
	Username  string
	Identity  adminapi.SessionIdentity
	CSRFToken string
	ExpiresAt time.Time
}

type sessionStore struct {
	mu       sync.RWMutex
	ttl      time.Duration
	now      func() time.Time
	sessions map[string]*session
}

func newSessionStore(ttl time.Duration, now func() time.Time) *sessionStore {
	if now == nil {
		now = time.Now
	}
	return &sessionStore{
		ttl:      ttl,
		now:      now,
		sessions: make(map[string]*session),
	}
}

func randomToken() (string, error) {
	var b [tokenBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// create issues a new session for username. If oldID is non-empty, that
// session is invalidated first (session rotation).
func (s *sessionStore) create(user *adminapi.User, oldID string) (*session, error) {
	id, err := randomToken()
	if err != nil {
		return nil, err
	}
	csrf, err := randomToken()
	if err != nil {
		return nil, err
	}

	now := s.now()
	sess := &session{
		ID:        id,
		Username:  user.Username,
		Identity:  user.Session,
		CSRFToken: csrf,
		ExpiresAt: now.Add(s.ttl),
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if oldID != "" {
		delete(s.sessions, oldID)
	}
	// Opportunistically prune expired sessions to keep memory bounded.
	if len(s.sessions) >= 128 {
		for k, v := range s.sessions {
			if !now.Before(v.ExpiresAt) {
				delete(s.sessions, k)
			}
		}
	}
	s.sessions[id] = sess
	cp := *sess
	return &cp, nil
}

func (s *sessionStore) get(id string) (*session, bool) {
	if id == "" {
		return nil, false
	}

	now := s.now()
	s.mu.RLock()
	sess, ok := s.sessions[id]
	if !ok {
		s.mu.RUnlock()
		return nil, false
	}
	expired := !now.Before(sess.ExpiresAt)
	cp := *sess
	s.mu.RUnlock()

	if expired {
		s.delete(id)
		return nil, false
	}
	return &cp, true
}

func (s *sessionStore) delete(id string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	delete(s.sessions, id)
	s.mu.Unlock()
}

func constantTimeEqual(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
