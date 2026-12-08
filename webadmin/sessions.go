package webadmin

import (
	"fmt"
	"net/http"
	"net/url"

	"github.com/klppl/nubbe/adminapi"
)

type sessionsPage struct {
	basePageData
	Username string
	Sessions []adminapi.AccountSession
}

func (s *server) handleSessions(w http.ResponseWriter, r *http.Request) {
	target := r.PathValue("username")
	if !canAccessUser(getAuthContext(r).user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to view this user's sessions.")
		return
	}
	sessions, err := s.svc.ListSessions(r.Context(), target)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	data := sessionsPage{s.newBaseData(r, "Sessions — Nubbe admin", "account"), target, sessions}
	s.popFlash(r, &data.basePageData)
	s.renderPage(w, http.StatusOK, "sessions", data)
}

func (s *server) handleRevokeSession(w http.ResponseWriter, r *http.Request) {
	target := r.PathValue("username")
	if !canAccessUser(getAuthContext(r).user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to revoke this user's sessions.")
		return
	}
	count, err := s.svc.RevokeSessions(r.Context(), target, r.PathValue("session"))
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.setFlash(r, fmt.Sprintf("Revoked %d session(s).", count), false)
	http.Redirect(w, r, s.url("/users/"+url.PathEscape(target)+"/sessions"), http.StatusSeeOther)
}
