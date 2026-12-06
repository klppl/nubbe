package webadmin

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/klppl/nubbe/adminapi"
)

type loginPageData struct {
	basePageData
	Username string
}

func (s *server) ensureLoginCSRF(w http.ResponseWriter, r *http.Request) (string, error) {
	if c, err := r.Cookie(loginCSRFCookieName); err == nil && len(c.Value) >= 32 {
		return c.Value, nil
	}
	tok, err := randomToken()
	if err != nil {
		return "", err
	}
	s.setLoginCSRFCookie(w, tok)
	return tok, nil
}

func (s *server) handleLoginGet(w http.ResponseWriter, r *http.Request) {
	if sess, ok := s.sessionFromRequest(r); ok {
		if us, err := s.svc.GetUser(r.Context(), sess.Username); err == nil && us.Enabled {
			http.Redirect(w, r, s.url("/"), http.StatusSeeOther)
			return
		}
	}

	csrfTok, err := s.ensureLoginCSRF(w, r)
	if err != nil {
		s.logger.Error("generate login csrf token", "err", err)
		s.renderError(w, r, http.StatusInternalServerError, "Unable to initialize login session.")
		return
	}

	d := loginPageData{
		basePageData: basePageData{
			Title:     "Sign in — Nubbe admin",
			CSRFToken: csrfTok,
		},
	}
	s.renderPage(w, http.StatusOK, "login", d)
}

func (s *server) handleLoginPost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid form submission.")
		return
	}

	// Verify login CSRF token (cookie matched against header or form field).
	csrfCookie, err := r.Cookie(loginCSRFCookieName)
	submittedCSRF := r.Header.Get("X-CSRF-Token")
	if submittedCSRF == "" {
		submittedCSRF = r.PostForm.Get("csrf_token")
	}
	if err != nil || !constantTimeEqual(csrfCookie.Value, submittedCSRF) {
		s.renderError(w, r, http.StatusForbidden, "Invalid or missing CSRF token.")
		return
	}

	username := strings.TrimSpace(r.PostForm.Get("username"))
	password := r.PostForm.Get("password")
	ip := remoteIP(r)
	userKey := strings.ToLower(username)

	if !s.ipRL.allowed(ip) || (userKey != "" && !s.userRL.allowed(userKey)) {
		d := loginPageData{
			basePageData: basePageData{
				Title:     "Sign in — Nubbe admin",
				CSRFToken: csrfCookie.Value,
				Error:     "Too many login attempts. Please wait a few minutes and try again.",
			},
			Username: username,
		}
		s.renderPage(w, http.StatusTooManyRequests, "login", d)
		return
	}

	user, err := s.svc.Authenticate(r.Context(), username, password)
	if err != nil {
		if errors.Is(err, adminapi.ErrUnauthorized) {
			s.ipRL.record(ip)
			if userKey != "" {
				s.userRL.record(userKey)
			}
			d := loginPageData{
				basePageData: basePageData{
					Title:     "Sign in — Nubbe admin",
					CSRFToken: csrfCookie.Value,
					Error:     "Invalid username or password.",
				},
				Username: username,
			}
			s.renderPage(w, http.StatusUnauthorized, "login", d)
			return
		}
		s.handleServiceError(w, r, err)
		return
	}

	// Rotate session ID on login: invalidate any prior session cookie.
	var oldID string
	if prev, err := r.Cookie(sessionCookieName); err == nil {
		oldID = prev.Value
	}
	sess, err := s.sessions.create(user.Username, oldID)
	if err != nil {
		s.logger.Error("create session", "err", err)
		s.renderError(w, r, http.StatusInternalServerError, "Unable to create session.")
		return
	}

	s.clearLoginCSRFCookie(w)
	s.setSessionCookie(w, sess)
	http.Redirect(w, r, s.url("/"), http.StatusSeeOther)
}

func (s *server) handleLogoutPost(w http.ResponseWriter, r *http.Request) {
	ac := getAuthContext(r)
	if ac != nil && ac.session != nil {
		s.sessions.delete(ac.session.ID)
	}
	s.clearSessionCookie(w)
	http.Redirect(w, r, s.url("/login"), http.StatusSeeOther)
}

type dashboardPageData struct {
	basePageData
	Status *adminapi.ServerStatus
	Users  []adminapi.UserStatus
}

func (s *server) loadDashboardData(r *http.Request) (*dashboardPageData, error) {
	ac := getAuthContext(r)
	st, err := s.svc.ServerStatus(r.Context())
	if err != nil {
		return nil, err
	}

	var users []adminapi.UserStatus
	if ac.user.Admin {
		users, err = s.svc.ListUsers(r.Context())
		if err != nil {
			return nil, err
		}
	} else {
		us, err := s.svc.GetUser(r.Context(), ac.user.Username)
		if err != nil {
			return nil, err
		}
		users = []adminapi.UserStatus{*us}
	}

	return &dashboardPageData{
		basePageData: s.newBaseData(r, "Nubbe admin", "dashboard"),
		Status:       st,
		Users:        users,
	}, nil
}

func (s *server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	d, err := s.loadDashboardData(r)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.renderPage(w, http.StatusOK, "dashboard", d)
}

func (s *server) handleStatusFragment(w http.ResponseWriter, r *http.Request) {
	d, err := s.loadDashboardData(r)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.renderFragment(w, http.StatusOK, "status_fragment", d)
}

type usersPageData struct {
	basePageData
	Users []adminapi.UserStatus
}

func (s *server) handleUsersList(w http.ResponseWriter, r *http.Request) {
	users, err := s.svc.ListUsers(r.Context())
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	d := usersPageData{
		basePageData: s.newBaseData(r, "Users — Nubbe admin", "users"),
		Users:        users,
	}
	s.renderPage(w, http.StatusOK, "users", d)
}

type userFormData struct {
	basePageData
	IsNew             bool
	CanEditPrivileged bool
	Username          string
	Nick              string
	Realname          string
	Admin             bool
	Enabled           bool
	MaxNetworks       string
}

func (s *server) handleUserNewGet(w http.ResponseWriter, r *http.Request) {
	d := userFormData{
		basePageData:      s.newBaseData(r, "New user — Nubbe admin", "users"),
		IsNew:             true,
		CanEditPrivileged: true,
		Enabled:           true,
		MaxNetworks:       "-1",
	}
	s.renderPage(w, http.StatusOK, "user_form", d)
}

func (s *server) handleUserCreatePost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid form submission.")
		return
	}

	username := strings.TrimSpace(r.PostForm.Get("username"))
	password := r.PostForm.Get("password")
	nick := strings.TrimSpace(r.PostForm.Get("nick"))
	realname := strings.TrimSpace(r.PostForm.Get("realname"))
	isAdmin := r.PostForm.Get("admin") == "on"
	isEnabled := r.PostForm.Get("enabled") == "on"
	maxNetRaw := strings.TrimSpace(r.PostForm.Get("max_networks"))

	d := userFormData{
		basePageData:      s.newBaseData(r, "New user — Nubbe admin", "users"),
		IsNew:             true,
		CanEditPrivileged: true,
		Username:          username,
		Nick:              nick,
		Realname:          realname,
		Admin:             isAdmin,
		Enabled:           isEnabled,
		MaxNetworks:       maxNetRaw,
	}

	maxNet := -1
	if maxNetRaw != "" {
		v, err := strconv.Atoi(maxNetRaw)
		if err != nil {
			d.Error = "Max networks must be an integer (-1 for server default)."
			s.renderPage(w, http.StatusBadRequest, "user_form", d)
			return
		}
		maxNet = v
	}

	params := adminapi.UserParams{
		Password:    &password,
		Admin:       &isAdmin,
		Enabled:     &isEnabled,
		Nick:        &nick,
		Realname:    &realname,
		MaxNetworks: &maxNet,
	}
	if _, err := s.svc.CreateUser(r.Context(), username, params); err != nil {
		if errors.Is(err, adminapi.ErrInvalid) {
			_, d.Error = mapServiceError(err)
			s.renderPage(w, http.StatusBadRequest, "user_form", d)
			return
		}
		s.handleServiceError(w, r, err)
		return
	}

	http.Redirect(w, r, s.url("/users"), http.StatusSeeOther)
}

func (s *server) handleUserEditGet(w http.ResponseWriter, r *http.Request) {
	ac := getAuthContext(r)
	target := r.PathValue("username")
	if !canAccessUser(ac.user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to view this user.")
		return
	}

	us, err := s.svc.GetUser(r.Context(), target)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}

	nav := "users"
	if !ac.user.Admin {
		nav = "account"
	}
	d := userFormData{
		basePageData:      s.newBaseData(r, "Edit user — Nubbe admin", nav),
		IsNew:             false,
		CanEditPrivileged: ac.user.Admin,
		Username:          us.Username,
		Nick:              us.Nick,
		Realname:          us.Realname,
		Admin:             us.Admin,
		Enabled:           us.Enabled,
		MaxNetworks:       strconv.Itoa(us.MaxNetworks),
	}
	s.renderPage(w, http.StatusOK, "user_form", d)
}

func (s *server) handleUserEditPost(w http.ResponseWriter, r *http.Request) {
	ac := getAuthContext(r)
	target := r.PathValue("username")
	if !canAccessUser(ac.user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to edit this user.")
		return
	}

	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid form submission.")
		return
	}

	nick := strings.TrimSpace(r.PostForm.Get("nick"))
	realname := strings.TrimSpace(r.PostForm.Get("realname"))
	password := r.PostForm.Get("password")

	nav := "users"
	if !ac.user.Admin {
		nav = "account"
	}
	d := userFormData{
		basePageData:      s.newBaseData(r, "Edit user — Nubbe admin", nav),
		IsNew:             false,
		CanEditPrivileged: ac.user.Admin,
		Username:          target,
		Nick:              nick,
		Realname:          realname,
	}

	params := adminapi.UserParams{
		Nick:     &nick,
		Realname: &realname,
	}
	if password != "" {
		params.Password = &password
	}

	// Only administrators may modify admin, enabled, or max_networks.
	if ac.user.Admin {
		isAdmin := r.PostForm.Get("admin") == "on"
		isEnabled := r.PostForm.Get("enabled") == "on"
		maxNetRaw := strings.TrimSpace(r.PostForm.Get("max_networks"))
		d.Admin = isAdmin
		d.Enabled = isEnabled
		d.MaxNetworks = maxNetRaw

		maxNet := -1
		if maxNetRaw != "" {
			v, err := strconv.Atoi(maxNetRaw)
			if err != nil {
				d.Error = "Max networks must be an integer (-1 for server default)."
				s.renderPage(w, http.StatusBadRequest, "user_form", d)
				return
			}
			maxNet = v
		}
		params.Admin = &isAdmin
		params.Enabled = &isEnabled
		params.MaxNetworks = &maxNet
	}

	if err := s.svc.UpdateUser(r.Context(), target, params); err != nil {
		if errors.Is(err, adminapi.ErrInvalid) {
			_, d.Error = mapServiceError(err)
			s.renderPage(w, http.StatusBadRequest, "user_form", d)
			return
		}
		s.handleServiceError(w, r, err)
		return
	}

	if ac.user.Admin {
		http.Redirect(w, r, s.url("/users"), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, s.url("/users/"+url.PathEscape(target)+"/edit"), http.StatusSeeOther)
}

func (s *server) handleUserDeletePost(w http.ResponseWriter, r *http.Request) {
	target := r.PathValue("username")
	if err := s.svc.DeleteUser(r.Context(), target); err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	http.Redirect(w, r, s.url("/users"), http.StatusSeeOther)
}

type networksPageData struct {
	basePageData
	TargetUser string
	Networks   []adminapi.NetworkStatus
}

func (s *server) handleNetworksList(w http.ResponseWriter, r *http.Request) {
	ac := getAuthContext(r)
	target := r.PathValue("username")
	if !canAccessUser(ac.user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to view these networks.")
		return
	}

	nets, err := s.svc.ListNetworks(r.Context(), target)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}

	nav := "users"
	if target == ac.user.Username {
		nav = "networks"
	}
	d := networksPageData{
		basePageData: s.newBaseData(r, "Networks — Nubbe admin", nav),
		TargetUser:   target,
		Networks:     nets,
	}
	s.renderPage(w, http.StatusOK, "networks", d)
}

type networkFormData struct {
	basePageData
	IsNew                 bool
	TargetUser            string
	NetworkID             int64
	Name                  string
	Addr                  string
	Nick                  string
	Username              string
	Realname              string
	HasPass               bool
	ConnectCommands       string
	CertFP                string
	TLSInsecureSkipVerify bool
	AutoAway              bool
	Enabled               bool
}

func (s *server) handleNetworkNewGet(w http.ResponseWriter, r *http.Request) {
	ac := getAuthContext(r)
	target := r.PathValue("username")
	if !canAccessUser(ac.user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to manage these networks.")
		return
	}
	if _, err := s.svc.GetUser(r.Context(), target); err != nil {
		s.handleServiceError(w, r, err)
		return
	}

	nav := "users"
	if target == ac.user.Username {
		nav = "networks"
	}
	d := networkFormData{
		basePageData: s.newBaseData(r, "New network — Nubbe admin", nav),
		IsNew:        true,
		TargetUser:   target,
		Enabled:      true,
	}
	s.renderPage(w, http.StatusOK, "network_form", d)
}

func parseConnectCommands(raw string) []string {
	lines := strings.Split(raw, "\n")
	var cmds []string
	for _, line := range lines {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line != "" {
			cmds = append(cmds, line)
		}
	}
	return cmds
}

func (s *server) handleNetworkCreatePost(w http.ResponseWriter, r *http.Request) {
	ac := getAuthContext(r)
	target := r.PathValue("username")
	if !canAccessUser(ac.user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to manage these networks.")
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid form submission.")
		return
	}

	name := strings.TrimSpace(r.PostForm.Get("name"))
	addr := strings.TrimSpace(r.PostForm.Get("addr"))
	nick := strings.TrimSpace(r.PostForm.Get("nick"))
	username := strings.TrimSpace(r.PostForm.Get("username"))
	realname := strings.TrimSpace(r.PostForm.Get("realname"))
	pass := r.PostForm.Get("pass")
	cmdsRaw := r.PostForm.Get("connect_commands")
	cmds := parseConnectCommands(cmdsRaw)
	certfp := strings.TrimSpace(r.PostForm.Get("certfp"))
	tlsInsecure := r.PostForm.Get("tls_insecure_skip_verify") == "on"
	autoAway := r.PostForm.Get("auto_away") == "on"
	enabled := r.PostForm.Get("enabled") == "on"

	params := adminapi.NetworkParams{
		Name:                  &name,
		Addr:                  &addr,
		Nick:                  &nick,
		Username:              &username,
		Realname:              &realname,
		Pass:                  &pass,
		ConnectCommands:       &cmds,
		CertFP:                &certfp,
		TLSInsecureSkipVerify: &tlsInsecure,
		AutoAway:              &autoAway,
		Enabled:               &enabled,
	}

	if _, err := s.svc.CreateNetwork(r.Context(), target, params); err != nil {
		if errors.Is(err, adminapi.ErrInvalid) {
			nav := "users"
			if target == ac.user.Username {
				nav = "networks"
			}
			_, msg := mapServiceError(err)
			d := networkFormData{
				basePageData:          s.newBaseData(r, "New network — Nubbe admin", nav),
				IsNew:                 true,
				TargetUser:            target,
				Name:                  name,
				Addr:                  addr,
				Nick:                  nick,
				Username:              username,
				Realname:              realname,
				ConnectCommands:       cmdsRaw,
				CertFP:                certfp,
				TLSInsecureSkipVerify: tlsInsecure,
				AutoAway:              autoAway,
				Enabled:               enabled,
			}
			d.Error = msg
			s.renderPage(w, http.StatusBadRequest, "network_form", d)
			return
		}
		s.handleServiceError(w, r, err)
		return
	}

	http.Redirect(w, r, s.url("/users/"+url.PathEscape(target)+"/networks"), http.StatusSeeOther)
}

func (s *server) handleNetworkEditGet(w http.ResponseWriter, r *http.Request) {
	ac := getAuthContext(r)
	target := r.PathValue("username")
	if !canAccessUser(ac.user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to view this network.")
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid network ID.")
		return
	}

	ns, err := s.svc.GetNetwork(r.Context(), target, id)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}

	nav := "users"
	if target == ac.user.Username {
		nav = "networks"
	}
	d := networkFormData{
		basePageData:          s.newBaseData(r, "Edit network — Nubbe admin", nav),
		IsNew:                 false,
		TargetUser:            target,
		NetworkID:             ns.ID,
		Name:                  ns.Name,
		Addr:                  ns.Addr,
		Nick:                  ns.Nick,
		Username:              ns.Username,
		Realname:              ns.Realname,
		HasPass:               ns.Pass != "",
		ConnectCommands:       strings.Join(ns.ConnectCommands, "\n"),
		CertFP:                ns.CertFP,
		TLSInsecureSkipVerify: ns.TLSInsecureSkipVerify,
		AutoAway:              ns.AutoAway,
		Enabled:               ns.Enabled,
	}
	s.renderPage(w, http.StatusOK, "network_form", d)
}

func (s *server) handleNetworkEditPost(w http.ResponseWriter, r *http.Request) {
	ac := getAuthContext(r)
	target := r.PathValue("username")
	if !canAccessUser(ac.user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to edit this network.")
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid network ID.")
		return
	}

	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid form submission.")
		return
	}

	name := strings.TrimSpace(r.PostForm.Get("name"))
	addr := strings.TrimSpace(r.PostForm.Get("addr"))
	nick := strings.TrimSpace(r.PostForm.Get("nick"))
	username := strings.TrimSpace(r.PostForm.Get("username"))
	realname := strings.TrimSpace(r.PostForm.Get("realname"))
	pass := r.PostForm.Get("pass")
	clearPass := r.PostForm.Get("clear_pass") == "on"
	cmdsRaw := r.PostForm.Get("connect_commands")
	cmds := parseConnectCommands(cmdsRaw)
	certfp := strings.TrimSpace(r.PostForm.Get("certfp"))
	tlsInsecure := r.PostForm.Get("tls_insecure_skip_verify") == "on"
	autoAway := r.PostForm.Get("auto_away") == "on"
	enabled := r.PostForm.Get("enabled") == "on"

	params := adminapi.NetworkParams{
		Name:                  &name,
		Addr:                  &addr,
		Nick:                  &nick,
		Username:              &username,
		Realname:              &realname,
		ConnectCommands:       &cmds,
		CertFP:                &certfp,
		TLSInsecureSkipVerify: &tlsInsecure,
		AutoAway:              &autoAway,
		Enabled:               &enabled,
	}
	if clearPass {
		empty := ""
		params.Pass = &empty
	} else if pass != "" {
		params.Pass = &pass
	}

	if err := s.svc.UpdateNetwork(r.Context(), target, id, params); err != nil {
		if errors.Is(err, adminapi.ErrInvalid) {
			nav := "users"
			if target == ac.user.Username {
				nav = "networks"
			}
			_, msg := mapServiceError(err)
			d := networkFormData{
				basePageData:          s.newBaseData(r, "Edit network — Nubbe admin", nav),
				IsNew:                 false,
				TargetUser:            target,
				NetworkID:             id,
				Name:                  name,
				Addr:                  addr,
				Nick:                  nick,
				Username:              username,
				Realname:              realname,
				ConnectCommands:       cmdsRaw,
				CertFP:                certfp,
				TLSInsecureSkipVerify: tlsInsecure,
				AutoAway:              autoAway,
				Enabled:               enabled,
			}
			d.Error = msg
			s.renderPage(w, http.StatusBadRequest, "network_form", d)
			return
		}
		s.handleServiceError(w, r, err)
		return
	}

	http.Redirect(w, r, s.url("/users/"+url.PathEscape(target)+"/networks"), http.StatusSeeOther)
}

func (s *server) handleNetworkDeletePost(w http.ResponseWriter, r *http.Request) {
	ac := getAuthContext(r)
	target := r.PathValue("username")
	if !canAccessUser(ac.user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to delete this network.")
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid network ID.")
		return
	}

	if err := s.svc.DeleteNetwork(r.Context(), target, id); err != nil {
		s.handleServiceError(w, r, err)
		return
	}

	http.Redirect(w, r, s.url("/users/"+url.PathEscape(target)+"/networks"), http.StatusSeeOther)
}

type logsPageData struct {
	basePageData
	Level string
	Limit int
	Logs  []adminapi.LogRecord
}

func parseLogFilter(r *http.Request) (levelName string, level slog.Level, limit int) {
	levelName = strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("level")))
	switch levelName {
	case "DEBUG":
		level = slog.LevelDebug
	case "WARN":
		level = slog.LevelWarn
	case "ERROR":
		level = slog.LevelError
	default:
		levelName = "INFO"
		level = slog.LevelInfo
	}

	limit = 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			if v > 500 {
				v = 500
			}
			limit = v
		}
	}
	return levelName, level, limit
}

func (s *server) loadLogsData(r *http.Request) (*logsPageData, error) {
	levelName, level, limit := parseLogFilter(r)
	logs, err := s.svc.RecentLogs(r.Context(), limit, level)
	if err != nil {
		return nil, err
	}
	return &logsPageData{
		basePageData: s.newBaseData(r, "Logs — Nubbe admin", "logs"),
		Level:        levelName,
		Limit:        limit,
		Logs:         logs,
	}, nil
}

func (s *server) handleLogs(w http.ResponseWriter, r *http.Request) {
	d, err := s.loadLogsData(r)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.renderPage(w, http.StatusOK, "logs", d)
}

func (s *server) handleLogsFragment(w http.ResponseWriter, r *http.Request) {
	d, err := s.loadLogsData(r)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.renderFragment(w, http.StatusOK, "logs_fragment", d)
}
