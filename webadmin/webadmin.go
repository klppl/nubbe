// Package webadmin implements a server-rendered web administration interface
// for Nubbe backed by adminapi.Service.
package webadmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

const (
	sessionCookieName   = "nubbe_session"
	loginCSRFCookieName = "nubbe_login_csrf"
	defaultSessionTTL   = 12 * time.Hour
	maxFormBodyBytes    = 1 << 20 // 1 MiB
)

// Options configures the webadmin HTTP handler.
type Options struct {
	Logger        *slog.Logger
	SecureCookies bool
	BasePath      string        // default "/"
	SessionTTL    time.Duration // default 12h
}

type authContext struct {
	session *session
	user    *adminapi.User
}

type contextKey int

const authCtxKey contextKey = 1

type server struct {
	svc           adminapi.Service
	logger        *slog.Logger
	secureCookies bool
	prefix        string // "" for "/", or "/admin" (no trailing slash)
	cookiePath    string // "/" or "/admin"
	sessionTTL    time.Duration

	sessions  *sessionStore
	ipRL      *rateLimiter
	authSlots chan struct{}
	userRL    *rateLimiter
	tmpls     *templateSet
	mux       *http.ServeMux

	flashes flashStore // one-shot messages after redirects, see pluginui.go
}

// New constructs an http.Handler serving the Nubbe web admin interface.
func New(svc adminapi.Service, opts Options) (http.Handler, error) {
	if svc == nil {
		return nil, errors.New("webadmin: service must not be nil")
	}

	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	ttl := opts.SessionTTL
	if ttl <= 0 {
		ttl = defaultSessionTTL
	}

	prefix, cookiePath, err := normalizeBasePath(opts.BasePath)
	if err != nil {
		return nil, err
	}

	tmpls, err := loadTemplates(prefix)
	if err != nil {
		return nil, err
	}

	staticHandler, err := staticFileHandler()
	if err != nil {
		return nil, err
	}

	s := &server{
		svc:           svc,
		logger:        logger,
		secureCookies: opts.SecureCookies,
		prefix:        prefix,
		cookiePath:    cookiePath,
		sessionTTL:    ttl,
		sessions:      newSessionStore(ttl, time.Now),
		authSlots:     make(chan struct{}, maxConcurrentLogins),
		ipRL:          newRateLimiter(defaultLoginLimit, defaultLoginWindow, time.Now),
		userRL:        newRateLimiter(defaultLoginLimit, defaultLoginWindow, time.Now),
		tmpls:         tmpls,
		mux:           http.NewServeMux(),
	}

	if registrar, ok := svc.(interface {
		RegisterBrowserSessions(adminapi.BrowserSessions)
	}); ok {
		registrar.RegisterBrowserSessions(s.sessions)
	}
	s.registerRoutes(staticHandler)
	return s.securityHeaders(s.basePathMiddleware(s.originCheck(s.mux))), nil
}

func normalizeBasePath(raw string) (prefix, cookiePath string, err error) {
	p := strings.TrimSpace(raw)
	if p == "" || p == "/" {
		return "", "/", nil
	}
	if !strings.HasPrefix(p, "/") {
		return "", "", fmt.Errorf("webadmin: BasePath %q must start with '/'", raw)
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "", "/", nil
	}
	return p, p, nil
}

func (s *server) url(p string) string {
	if p == "" || p == "/" {
		if s.prefix == "" {
			return "/"
		}
		return s.prefix + "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return s.prefix + p
}

func (s *server) registerRoutes(staticHandler http.Handler) {
	// Static assets (no auth required so login page can load CSS and htmx).
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", staticHandler))

	// Authentication.
	s.mux.HandleFunc("GET /login", s.handleLoginGet)
	s.mux.HandleFunc("POST /login", s.handleLoginPost)
	s.mux.Handle("POST /logout", s.requireAuth(http.HandlerFunc(s.handleLogoutPost)))

	// Dashboard and htmx live status polling.
	s.mux.Handle("GET /{$}", s.requireAuth(http.HandlerFunc(s.handleDashboard)))
	s.mux.Handle("GET /fragments/status", s.requireAuth(http.HandlerFunc(s.handleStatusFragment)))

	// Users (admin only for list/create/delete; admin or self for edit).
	s.mux.Handle("GET /users", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleUsersList))))
	s.mux.Handle("GET /users/new", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleUserNewGet))))
	s.mux.Handle("POST /users", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleUserCreatePost))))
	s.mux.Handle("GET /users/{username}/edit", s.requireAuth(http.HandlerFunc(s.handleUserEditGet)))
	s.mux.Handle("POST /users/{username}/edit", s.requireAuth(http.HandlerFunc(s.handleUserEditPost)))
	s.mux.Handle("POST /users/{username}/delete", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleUserDeletePost))))

	if _, ok := s.svc.(adminapi.BrowserTwoFactor); ok {
		s.mux.Handle("GET /users/{username}/two-factor", s.requireAuth(http.HandlerFunc(s.handleTwoFactor)))
		s.mux.Handle("POST /users/{username}/two-factor/enroll", s.requireAuth(http.HandlerFunc(s.handleTOTPEnroll)))
		s.mux.Handle("POST /users/{username}/two-factor/confirm", s.requireAuth(http.HandlerFunc(s.handleTOTPConfirm)))
		s.mux.Handle("POST /users/{username}/two-factor/reset", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleTOTPReset))))
	}
	s.mux.Handle("GET /users/{username}/config", s.requireAuth(http.HandlerFunc(s.handleAccountConfig)))
	s.mux.Handle("GET /users/{username}/config/export", s.requireAuth(http.HandlerFunc(s.handleExportAccountConfig)))
	s.mux.Handle("POST /users/{username}/config/{stage}", s.requireAuth(http.HandlerFunc(s.handleImportAccountConfig)))
	s.mux.Handle("GET /users/{username}/app-passwords", s.requireAuth(http.HandlerFunc(s.handleAppPasswords)))
	s.mux.Handle("POST /users/{username}/app-passwords", s.requireAuth(http.HandlerFunc(s.handleCreateAppPassword)))
	s.mux.Handle("POST /users/{username}/app-passwords/{id}/revoke", s.requireAuth(http.HandlerFunc(s.handleRevokeAppPassword)))
	s.mux.Handle("GET /users/{username}/sessions", s.requireAuth(http.HandlerFunc(s.handleSessions)))
	s.mux.Handle("POST /users/{username}/sessions/{session}", s.requireAuth(http.HandlerFunc(s.handleRevokeSession)))

	s.mux.Handle("GET /users/{username}/uploads", s.requireAuth(http.HandlerFunc(s.handleUploads)))
	s.mux.Handle("POST /users/{username}/uploads/{upload}", s.requireAuth(http.HandlerFunc(s.handleDeleteUpload)))
	s.mux.Handle("GET /server/audit", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleAudit))))
	s.mux.Handle("GET /server/history-usage", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleHistoryUsage))))
	s.mux.Handle("GET /users/{username}/history-usage", s.requireAuth(http.HandlerFunc(s.handleHistoryUsage)))
	s.mux.Handle("GET /server/uploads", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleUploads))))

	// Networks (admin or self).
	s.mux.Handle("GET /users/{username}/networks", s.requireAuth(http.HandlerFunc(s.handleNetworksList)))
	s.mux.Handle("GET /users/{username}/networks/new", s.requireAuth(http.HandlerFunc(s.handleNetworkNewGet)))
	s.mux.Handle("POST /users/{username}/networks", s.requireAuth(http.HandlerFunc(s.handleNetworkCreatePost)))
	s.mux.Handle("GET /users/{username}/networks/{id}/edit", s.requireAuth(http.HandlerFunc(s.handleNetworkEditGet)))
	s.mux.Handle("POST /users/{username}/networks/{id}/edit", s.requireAuth(http.HandlerFunc(s.handleNetworkEditPost)))
	s.mux.Handle("POST /users/{username}/networks/{id}/perform", s.requireAuth(http.HandlerFunc(s.handleNetworkPerformPost)))
	s.mux.Handle("POST /users/{username}/networks/{id}/delete", s.requireAuth(http.HandlerFunc(s.handleNetworkDeletePost)))

	// Logs (admin only).
	s.mux.Handle("GET /logs", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleLogs))))
	s.mux.Handle("GET /fragments/logs", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleLogsFragment))))

	// Feature areas (each in its own file).
	s.registerChannelRoutes()
	s.registerNetAuthRoutes()
	s.registerOpsRoutes()
	s.registerUserPluginRoutes()
	s.registerPluginUIRoutes()
	s.registerHistoryRoutes()
	s.registerInspectorRoutes()
	s.registerCertRotationRoutes()
}

func (s *server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func (s *server) basePathMiddleware(next http.Handler) http.Handler {
	if s.prefix == "" {
		return next
	}
	stripped := http.StripPrefix(s.prefix, next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == s.prefix {
			http.Redirect(w, r, s.prefix+"/", http.StatusFound)
			return
		}
		if !strings.HasPrefix(r.URL.Path, s.prefix+"/") {
			s.renderError(w, r, http.StatusNotFound, "Page not found.")
			return
		}
		stripped.ServeHTTP(w, r)
	})
}

func isStateChangingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func (s *server) originCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isStateChangingMethod(r.Method) {
			if origins, present := r.Header["Origin"]; present {
				if len(origins) != 1 || !originMatchesHost(origins[0], r.Host) {
					s.renderError(w, r, http.StatusForbidden, "Cross-origin request rejected.")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func originMatchesHost(origin, host string) bool {
	if origin == "" || host == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	return normalizeHostPort(u.Host, u.Scheme) == normalizeHostPort(host, u.Scheme)
}

func normalizeHostPort(hostport, scheme string) string {
	hp := strings.ToLower(strings.TrimSpace(hostport))
	h, p, err := net.SplitHostPort(hp)
	if err != nil {
		return hp
	}
	if (scheme == "http" && p == "80") || (scheme == "https" && p == "443") {
		if strings.Contains(h, ":") {
			return "[" + h + "]"
		}
		return h
	}
	return hp
}

func (s *server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, ok := s.sessionFromRequest(r)
		if !ok {
			s.redirectToLogin(w, r)
			return
		}

		us, err := s.svc.GetUser(r.Context(), sess.Username)
		if err != nil {
			if errors.Is(err, adminapi.ErrNotFound) {
				s.sessions.delete(sess.ID)
				s.clearSessionCookie(w)
				s.redirectToLogin(w, r)
				return
			}
			s.handleServiceError(w, r, err)
			return
		}
		if !us.Enabled || sess.Identity.Generation == 0 || sess.Identity != us.Session {
			s.sessions.delete(sess.ID)
			s.clearSessionCookie(w)
			s.redirectToLogin(w, r)
			return
		}

		// Verify per-session CSRF token on every state-changing request.
		if isStateChangingMethod(r.Method) {
			r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
			if !s.validSessionCSRF(r, sess.CSRFToken) {
				s.renderError(w, r, http.StatusForbidden, "Invalid or missing CSRF token.")
				return
			}
		}

		userCopy := us.User
		ctx := context.WithValue(r.Context(), authCtxKey, &authContext{
			session: sess,
			user:    &userCopy,
		})
		ctx = adminapi.WithAuditActor(ctx, adminapi.AuditActor{Surface: "web", Name: us.Username})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ac := getAuthContext(r)
		if ac == nil || !ac.user.Admin {
			if isStateChangingMethod(r.Method) {
				if recorder, ok := s.svc.(interface{ RecordAuditDenial(context.Context, string) }); ok {
					recorder.RecordAuditDenial(r.Context(), "admin operation")
				}
			}
			s.renderError(w, r, http.StatusForbidden, "Administrator privileges are required.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func getAuthContext(r *http.Request) *authContext {
	ac, _ := r.Context().Value(authCtxKey).(*authContext)
	return ac
}

func canAccessUser(current *adminapi.User, targetUsername string) bool {
	if current == nil {
		return false
	}
	return current.Admin || current.Username == targetUsername
}

func (s *server) sessionFromRequest(r *http.Request) (*session, bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return nil, false
	}
	return s.sessions.get(c.Value)
}

func (s *server) validSessionCSRF(r *http.Request, expected string) bool {
	if hdr := r.Header.Get("X-CSRF-Token"); hdr != "" {
		return constantTimeEqual(hdr, expected)
	}
	if err := r.ParseForm(); err != nil {
		return false
	}
	return constantTimeEqual(r.PostForm.Get("csrf_token"), expected)
}

func (s *server) setSessionCookie(w http.ResponseWriter, sess *session) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sess.ID,
		Path:     s.cookiePath,
		Expires:  sess.ExpiresAt,
		MaxAge:   int(s.sessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   s.secureCookies,
		SameSite: http.SameSiteStrictMode,
	})
}

func (s *server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     s.cookiePath,
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.secureCookies,
		SameSite: http.SameSiteStrictMode,
	})
}

func (s *server) setLoginCSRFCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     loginCSRFCookieName,
		Value:    token,
		Path:     s.cookiePath,
		HttpOnly: true,
		Secure:   s.secureCookies,
		SameSite: http.SameSiteStrictMode,
	})
}

func (s *server) clearLoginCSRFCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     loginCSRFCookieName,
		Value:    "",
		Path:     s.cookiePath,
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.secureCookies,
		SameSite: http.SameSiteStrictMode,
	})
}

func (s *server) redirectToLogin(w http.ResponseWriter, r *http.Request) {
	loginURL := s.url("/login")
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", loginURL)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	http.Redirect(w, r, loginURL, http.StatusSeeOther)
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return host
}

func mapServiceError(err error) (status int, msg string) {
	switch {
	case errors.Is(err, adminapi.ErrUnauthorized):
		return http.StatusUnauthorized, "Authentication failed."
	case errors.Is(err, adminapi.ErrForbidden):
		return http.StatusForbidden, "You do not have permission to perform this action."
	case errors.Is(err, adminapi.ErrNotFound):
		return http.StatusNotFound, "The requested resource was not found."
	case errors.Is(err, adminapi.ErrInvalid):
		if err == adminapi.ErrInvalid || err.Error() == "" {
			return http.StatusBadRequest, "Invalid request."
		}
		return http.StatusBadRequest, err.Error()
	default:
		return http.StatusInternalServerError, "An internal server error occurred."
	}
}

func (s *server) handleServiceError(w http.ResponseWriter, r *http.Request, err error) {
	status, msg := mapServiceError(err)
	if status == http.StatusInternalServerError {
		s.logger.Error("adminapi service error", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	s.renderError(w, r, status, msg)
}

type basePageData struct {
	Title         string
	Nav           string
	CurrentUser   *adminapi.User
	CSRFToken     string
	HXHeadersJSON string
	Error         string
	Flash         string
}

func (s *server) newBaseData(r *http.Request, title, nav string) basePageData {
	d := basePageData{
		Title: title,
		Nav:   nav,
	}
	if ac := getAuthContext(r); ac != nil {
		d.CurrentUser = ac.user
		d.CSRFToken = ac.session.CSRFToken
		if b, err := json.Marshal(map[string]string{"X-CSRF-Token": ac.session.CSRFToken}); err == nil {
			d.HXHeadersJSON = string(b)
		}
	}
	return d
}

type errorPageData struct {
	basePageData
	Status  int
	Message string
}

func (s *server) renderError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(msg))
		return
	}
	d := errorPageData{
		basePageData: s.newBaseData(r, fmt.Sprintf("%d — Nubbe admin", status), ""),
		Status:       status,
		Message:      msg,
	}
	s.renderPage(w, status, "error", d)
}
