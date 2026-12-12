package webadmin

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/internal/totp"
)

func init() {
	registerPage("two_factor", "templates/two_factor.html")
}

type totpPage struct {
	basePageData
	Username             string
	Self, Admin, Enabled bool
	Secret, URI          string
	Recovery             []string
}

func (s *server) showTwoFactor(w http.ResponseWriter, r *http.Request, status int, errorText string, recovery []string) {
	ac := getAuthContext(r)
	username := r.PathValue("username")
	self := username == ac.user.Username
	if !self && !ac.user.Admin {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to manage this account.")
		return
	}
	service := s.svc.(adminapi.BrowserTwoFactor)
	enabled, err := service.BrowserTOTPEnabled(r.Context(), username)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	data := totpPage{
		basePageData: s.newBaseData(r, "Two-factor authentication — Nubbe admin", "account"),
		Username:     username, Self: self, Admin: ac.user.Admin, Enabled: enabled, Recovery: recovery,
	}
	data.Error = errorText
	if self && !enabled {
		if session, ok := s.sessions.get(ac.session.ID); ok && s.sessions.now().Before(session.totpDeadline) {
			data.Secret = session.totpSecret
			data.URI = totp.URI("Nubbe", username, data.Secret)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	s.renderPage(w, status, "two_factor", data)
}

func (s *server) handleTwoFactor(w http.ResponseWriter, r *http.Request) {
	s.showTwoFactor(w, r, http.StatusOK, "", nil)
}

func (s *server) handleTOTPEnroll(w http.ResponseWriter, r *http.Request) {
	ac := getAuthContext(r)
	username := r.PathValue("username")
	if username != ac.user.Username {
		s.renderError(w, r, http.StatusForbidden, "Sign in to the account to set up its authenticator.")
		return
	}
	enabled, err := s.svc.(adminapi.BrowserTwoFactor).BrowserTOTPEnabled(r.Context(), username)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	if enabled {
		s.showTwoFactor(w, r, http.StatusConflict, "Two-factor authentication is already enabled.", nil)
		return
	}
	if !s.reserveLogin(remoteIP(r), strings.ToLower(username)) {
		s.showTwoFactor(w, r, http.StatusTooManyRequests, "Too many attempts. Try again in a few minutes.", nil)
		return
	}
	user, err := s.svc.Authenticate(r.Context(), username, r.PostFormValue("password"))
	<-s.authSlots
	if err != nil || user == nil || user.Session != ac.session.Identity {
		s.showTwoFactor(w, r, http.StatusUnauthorized, "Enter your current account password.", nil)
		return
	}
	secret, err := totp.GenerateSecret()
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	if !s.sessions.setTOTPEnrollment(ac.session.ID, secret) {
		s.redirectToLogin(w, r)
		return
	}
	http.Redirect(w, r, s.url("/users/"+url.PathEscape(username)+"/two-factor"), http.StatusSeeOther)
}

func (s *server) handleTOTPConfirm(w http.ResponseWriter, r *http.Request) {
	ac := getAuthContext(r)
	username := r.PathValue("username")
	if username != ac.user.Username {
		s.renderError(w, r, http.StatusForbidden, "Sign in to the account to confirm its authenticator.")
		return
	}
	if ac.session.totpSecret == "" || !s.sessions.now().Before(ac.session.totpDeadline) {
		s.showTwoFactor(w, r, http.StatusBadRequest, "Start a new enrollment.", nil)
		return
	}
	if !s.reserveLogin(remoteIP(r), strings.ToLower(username)) {
		s.showTwoFactor(w, r, http.StatusTooManyRequests, "Too many attempts. Try again in a few minutes.", nil)
		return
	}
	user := *ac.user
	user.Session = ac.session.Identity
	recovery, err := s.svc.(adminapi.BrowserTwoFactor).EnableBrowserTOTP(r.Context(), user, ac.session.totpSecret, r.PostFormValue("otp"))
	<-s.authSlots
	if errors.Is(err, adminapi.ErrInvalid) {
		s.showTwoFactor(w, r, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.sessions.delete(ac.session.ID)
	s.sessions.invalidateUser(username)
	s.clearSessionCookie(w)
	w.Header().Set("Cache-Control", "no-store")
	data := totpPage{
		basePageData: s.newBaseData(r, "Recovery codes — Nubbe admin", "account"),
		Username:     username, Enabled: true, Recovery: recovery,
	}
	s.renderPage(w, http.StatusOK, "two_factor", data)
}

func (s *server) handleTOTPReset(w http.ResponseWriter, r *http.Request) {
	username := r.PathValue("username")
	if err := s.svc.(adminapi.BrowserTwoFactor).ResetBrowserTOTP(r.Context(), username); err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.sessions.invalidateUser(username)
	http.Redirect(w, r, s.url("/users/"+url.PathEscape(username)+"/two-factor"), http.StatusSeeOther)
}
