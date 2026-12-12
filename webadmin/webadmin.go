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
	"strconv"
	"strings"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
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
	// SessionVerifyCacheTTL caches verified session identities per session
	// to avoid repeating GetUser lookups on every request. Zero disables caching.
	SessionVerifyCacheTTL time.Duration
}

type authContext struct {
	session *session
	user    *adminapi.User
}

type contextKey int

const authCtxKey contextKey = 1

type server struct {
	svc                   adminapi.Service
	logger                *slog.Logger
	secureCookies         bool
	prefix                string // "" for "/", or "/admin" (no trailing slash)
	cookiePath            string // "/" or "/admin"
	sessionTTL            time.Duration
	sessionVerifyCacheTTL time.Duration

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
		svc:                   svc,
		logger:                logger,
		secureCookies:         opts.SecureCookies,
		prefix:                prefix,
		cookiePath:            cookiePath,
		sessionTTL:            ttl,
		sessionVerifyCacheTTL: opts.SessionVerifyCacheTTL,
		sessions:              newSessionStore(ttl, time.Now),
		authSlots:             make(chan struct{}, maxConcurrentLogins),
		ipRL:                  newRateLimiter(defaultLoginLimit, defaultLoginWindow, time.Now),
		userRL:                newRateLimiter(defaultLoginLimit, defaultLoginWindow, time.Now),
		tmpls:                 tmpls,
		mux:                   http.NewServeMux(),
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

func (s *server) handleAuth(pattern string, fn http.HandlerFunc) {
	s.mux.Handle(pattern, s.requireAuth(fn))
}

func (s *server) handleAdmin(pattern string, fn http.HandlerFunc) {
	s.mux.Handle(pattern, s.requireAuth(s.requireAdmin(fn)))
}

func (s *server) registerRoutes(staticHandler http.Handler) {
	// Static assets (no auth required so login page can load CSS and htmx).
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", staticHandler))

	// Authentication.
	s.mux.HandleFunc("GET /login", s.handleLoginGet)
	s.mux.HandleFunc("POST /login", s.handleLoginPost)
	s.handleAuth("POST /logout", s.handleLogoutPost)

	// Dashboard and htmx live status polling.
	s.handleAuth("GET /{$}", s.handleDashboard)
	s.handleAuth("GET /fragments/status", s.handleStatusFragment)

	// Users (admin only for list/create/delete; admin or self for edit).
	s.handleAdmin("GET /users", s.handleUsersList)
	s.handleAdmin("GET /users/new", s.handleUserNewGet)
	s.handleAdmin("POST /users", s.handleUserCreatePost)
	s.handleAuth("GET /users/{username}/edit", s.handleUserEditGet)
	s.handleAuth("POST /users/{username}/edit", s.handleUserEditPost)
	s.handleAdmin("POST /users/{username}/delete", s.handleUserDeletePost)

	if _, ok := s.svc.(adminapi.BrowserTwoFactor); ok {
		s.handleAuth("GET /users/{username}/two-factor", s.handleTwoFactor)
		s.handleAuth("POST /users/{username}/two-factor/enroll", s.handleTOTPEnroll)
		s.handleAuth("POST /users/{username}/two-factor/confirm", s.handleTOTPConfirm)
		s.handleAdmin("POST /users/{username}/two-factor/reset", s.handleTOTPReset)
	}
	s.handleAuth("GET /users/{username}/config", s.handleAccountConfig)
	s.handleAuth("GET /users/{username}/config/export", s.handleExportAccountConfig)
	s.handleAuth("POST /users/{username}/config/{stage}", s.handleImportAccountConfig)
	s.handleAuth("GET /users/{username}/app-passwords", s.handleAppPasswords)
	s.handleAuth("POST /users/{username}/app-passwords", s.handleCreateAppPassword)
	s.handleAuth("POST /users/{username}/app-passwords/{id}/revoke", s.handleRevokeAppPassword)
	s.handleAuth("GET /users/{username}/sessions", s.handleSessions)
	s.handleAuth("POST /users/{username}/sessions/{session}", s.handleRevokeSession)

	s.handleAuth("GET /users/{username}/uploads", s.handleUploads)
	s.handleAuth("POST /users/{username}/uploads/{upload}", s.handleDeleteUpload)
	s.handleAdmin("GET /server/audit", s.handleAudit)
	s.handleAdmin("GET /server/history-usage", s.handleHistoryUsage)
	s.handleAuth("GET /users/{username}/history-usage", s.handleHistoryUsage)
	s.handleAdmin("GET /server/uploads", s.handleUploads)

	// Networks (admin or self).
	s.handleAuth("GET /users/{username}/networks", s.handleNetworksList)
	s.handleAuth("GET /users/{username}/networks/new", s.handleNetworkNewGet)
	s.handleAuth("POST /users/{username}/networks", s.handleNetworkCreatePost)
	s.handleAuth("GET /users/{username}/networks/{id}/edit", s.handleNetworkEditGet)
	s.handleAuth("POST /users/{username}/networks/{id}/edit", s.handleNetworkEditPost)
	s.handleAuth("POST /users/{username}/networks/{id}/perform", s.handleNetworkPerformPost)
	s.handleAuth("POST /users/{username}/networks/{id}/delete", s.handleNetworkDeletePost)

	// Logs (admin only).
	s.handleAdmin("GET /logs", s.handleLogs)
	s.handleAdmin("GET /fragments/logs", s.handleLogsFragment)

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

		var user *adminapi.User
		if s.sessionVerifyCacheTTL > 0 {
			user, _ = s.sessions.cachedUser(sess.ID)
		}
		if user == nil {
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
			userCopy := us.User
			user = &userCopy
			if s.sessionVerifyCacheTTL > 0 {
				s.sessions.setVerifiedUser(sess.ID, userCopy, s.sessionVerifyCacheTTL)
			}
		}

		// Verify per-session CSRF token on every state-changing request.
		if isStateChangingMethod(r.Method) {
			r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
			if !s.validSessionCSRF(r, sess.CSRFToken) {
				s.renderError(w, r, http.StatusForbidden, "Invalid or missing CSRF token.")
				return
			}
		}

		ctx := context.WithValue(r.Context(), authCtxKey, &authContext{
			session: sess,
			user:    user,
		})
		ctx = adminapi.WithAuditActor(ctx, adminapi.AuditActor{Surface: "web", Name: user.Username})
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

// parseNetworkTarget authorizes access to the route's {username} and parses its
// positive {id} path parameter. On failure it renders the appropriate error page.
func (s *server) parseNetworkTarget(w http.ResponseWriter, r *http.Request, forbiddenMsg string) (string, int64, bool) {
	ac := getAuthContext(r)
	target := r.PathValue("username")
	if !canAccessUser(ac.user, target) {
		s.renderError(w, r, http.StatusForbidden, forbiddenMsg)
		return "", 0, false
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.renderError(w, r, http.StatusBadRequest, "Invalid network ID.")
		return "", 0, false
	}
	return target, id, true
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
	status, _ = httpapi.ServiceErrorStatus(err)
	switch status {
	case http.StatusUnauthorized:
		return status, "Authentication failed."
	case http.StatusForbidden:
		return status, "You do not have permission to perform this action."
	case http.StatusNotFound:
		return status, "The requested resource was not found."
	case http.StatusBadRequest:
		if err == adminapi.ErrInvalid || err.Error() == "" {
			return status, "Invalid request."
		}
		return status, err.Error()
	case http.StatusNotImplemented:
		if err == adminapi.ErrNotImplemented || err.Error() == "" {
			return status, "This feature is not available."
		}
		return status, err.Error()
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
