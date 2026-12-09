package webadmin

import (
	"net/http"
	"net/url"

	"github.com/klppl/nubbe/adminapi"
)

func init() {
	registerPage("app_passwords", "templates/app_passwords.html")
}

type appPasswordsPage struct {
	basePageData
	Username string
	Items    []adminapi.AppPassword
	Created  adminapi.CreatedAppPassword
}

func (s *server) allowAppPasswords(w http.ResponseWriter, r *http.Request) bool {
	if !canAccessUser(getAuthContext(r).user, r.PathValue("username")) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to manage this account.")
		return false
	}
	return true
}

func (s *server) handleAppPasswords(w http.ResponseWriter, r *http.Request) {
	if !s.allowAppPasswords(w, r) {
		return
	}
	username := r.PathValue("username")
	items, err := s.svc.ListAppPasswords(r.Context(), username)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	data := appPasswordsPage{s.newBaseData(r, "App passwords — Nubbe admin", "account"), username, items, adminapi.CreatedAppPassword{}}
	s.popFlash(r, &data.basePageData)
	s.renderPage(w, http.StatusOK, "app_passwords", data)
}

func (s *server) handleCreateAppPassword(w http.ResponseWriter, r *http.Request) {
	if !s.allowAppPasswords(w, r) {
		return
	}
	username := r.PathValue("username")
	item, err := s.svc.CreateAppPassword(r.Context(), username, r.PostFormValue("name"))
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	data := appPasswordsPage{s.newBaseData(r, "App password created — Nubbe admin", "account"), username, nil, item}
	s.renderPage(w, http.StatusCreated, "app_passwords", data)
}

func (s *server) handleRevokeAppPassword(w http.ResponseWriter, r *http.Request) {
	if !s.allowAppPasswords(w, r) {
		return
	}
	username := r.PathValue("username")
	if err := s.svc.RevokeAppPassword(r.Context(), username, r.PathValue("id")); err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.setFlash(r, "App password revoked.", false)
	http.Redirect(w, r, s.url("/users/"+url.PathEscape(username)+"/app-passwords"), http.StatusSeeOther)
}
