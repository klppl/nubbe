package webadmin

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"sync"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

const tokenBytes = 32

type session struct {
	ID            string
	Username      string
	Identity      adminapi.SessionIdentity
	CSRFToken     string
	ExpiresAt     time.Time
	Since         time.Time
	IP            string
	totpSecret    string
	totpDeadline  time.Time
	configPreview *accountConfigPreview
	verifiedUser  *adminapi.User
	verifiedUntil time.Time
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
func (s *sessionStore) create(user *adminapi.User, oldID, ip string) (*session, error) {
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
		Since:     now,
		IP:        ip,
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

// cachedUser returns the session's recently verified user if it is still within
// its verification cache window.
func (s *sessionStore) cachedUser(id string) (*adminapi.User, bool) {
	if id == "" {
		return nil, false
	}
	now := s.now()
	s.mu.RLock()
	defer s.mu.RUnlock()
	sess, ok := s.sessions[id]
	if !ok || !now.Before(sess.ExpiresAt) || sess.verifiedUser == nil || !now.Before(sess.verifiedUntil) {
		return nil, false
	}
	u := *sess.verifiedUser
	return &u, true
}

// setVerifiedUser caches a freshly verified user snapshot on the session for ttl.
func (s *sessionStore) setVerifiedUser(id string, user adminapi.User, ttl time.Duration) {
	if id == "" || ttl <= 0 {
		return
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[id]
	if !ok || !now.Before(sess.ExpiresAt) || sess.Identity != user.Session {
		return
	}
	u := user
	sess.verifiedUser = &u
	sess.verifiedUntil = now.Add(ttl)
}

// invalidateUser drops cached identity snapshots for every session belonging
// to username so the next request re-verifies against the service.
func (s *sessionStore) invalidateUser(username string) {
	if username == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.sessions {
		if sess.Username == username {
			sess.verifiedUser = nil
			sess.verifiedUntil = time.Time{}
		}
	}
}

func constantTimeEqual(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (s *sessionStore) BrowserSessions(identity adminapi.SessionIdentity, username, id string, revoke bool) []adminapi.AccountSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	var sessions []adminapi.AccountSession
	now := s.now()
	for token, session := range s.sessions {
		if session.Username != username || session.Identity != identity || !now.Before(session.ExpiresAt) {
			continue
		}
		digest := sha256.Sum256([]byte(token))
		publicID := "web-" + base64.RawURLEncoding.EncodeToString(digest[:])
		if id != "" && id != "all" && id != publicID {
			continue
		}
		sessions = append(sessions, adminapi.AccountSession{ID: publicID, Kind: "web", IP: session.IP, Since: session.Since})
		if revoke {
			delete(s.sessions, token)
		}
	}
	return sessions
}

func (s *sessionStore) setTOTPEnrollment(id, secret string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.sessions[id]
	now := s.now()
	if session == nil || !now.Before(session.ExpiresAt) {
		return false
	}
	session.totpSecret = secret
	session.totpDeadline = now.Add(10 * time.Minute)
	return true
}

type accountConfigPreview struct {
	username       string
	checksum       [32]byte
	includeSecrets bool
	expires        time.Time
}

// checkAccountConfigPreview stores the preview or consumes its matching
// confirmation. The browser holds the document and the session retains only
// the checksum.
func (s *sessionStore) checkAccountConfigPreview(id, username string, doc []byte, includeSecrets, preview bool) bool {
	checksum := sha256.Sum256(doc)
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.sessions[id]
	now := s.now()
	if session == nil || !now.Before(session.ExpiresAt) {
		return false
	}
	if preview {
		session.configPreview = &accountConfigPreview{username, checksum, includeSecrets, now.Add(10 * time.Minute)}
		return true
	}
	pending := session.configPreview
	if pending == nil || !now.Before(pending.expires) || pending.username != username ||
		pending.checksum != checksum || pending.includeSecrets != includeSecrets {
		return false
	}
	session.configPreview = nil
	return true
}
