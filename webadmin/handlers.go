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

func (s *server) reserveLogin(ip, username string) bool {
	select {
	case s.authSlots <- struct{}{}:
	default:
		return false
	}
	if !s.ipRL.reserve(ip) || !s.userRL.reserve(username) {
		<-s.authSlots
		return false
	}
	return true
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
	if len(username) > maxLoginUsernameBytes || len(userKey) > maxLoginUsernameBytes {
		s.renderError(w, r, http.StatusBadRequest, "Username exceeds 256 bytes.")
		return
	}

	if !s.reserveLogin(ip, userKey) {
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
	if verifier, ok := s.svc.(adminapi.BrowserTwoFactor); ok && err == nil {
		err = verifier.VerifyBrowserTOTP(r.Context(), *user, r.PostForm.Get("otp"))
	}
	<-s.authSlots
	if err != nil {
		if errors.Is(err, adminapi.ErrUnauthorized) {
			d := loginPageData{
				basePageData: basePageData{
					Title:     "Sign in — Nubbe admin",
					CSRFToken: csrfCookie.Value,
					Error:     "Invalid username, password, or two-factor code.",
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
	sess, err := s.sessions.create(user, oldID, remoteIP(r))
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
	IsNew              bool
	CanEditPrivileged  bool
	TwoFactorAvailable bool
	Username           string
	Nick               string
	Realname           string
	AwayMessage        string
	AwayDelay          string
	AwayNick           string
	Buffextras         bool
	Admin              bool
	Enabled            bool
	MaxNetworks        string
}

func (s *server) handleUserNewGet(w http.ResponseWriter, r *http.Request) {
	d := userFormData{
		basePageData:      s.newBaseData(r, "New user — Nubbe admin", "users"),
		IsNew:             true,
		CanEditPrivileged: true,
		Enabled:           true,
		MaxNetworks:       "-1",
		AwayDelay:         "0",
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
	awayMessage := strings.TrimSpace(r.PostForm.Get("away_message"))
	awayDelayRaw := strings.TrimSpace(r.PostForm.Get("away_delay"))
	awayNick := strings.TrimSpace(r.PostForm.Get("away_nick"))
	buffextras := r.PostForm.Get("buffextras") == "on"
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
		AwayMessage:       awayMessage,
		AwayDelay:         awayDelayRaw,
		AwayNick:          awayNick,
		Buffextras:        buffextras,
		Admin:             isAdmin,
		Enabled:           isEnabled,
		MaxNetworks:       maxNetRaw,
	}

	awayDelay := 0
	if awayDelayRaw != "" {
		v, err := adminapi.ParseAwayDelay(awayDelayRaw, false)
		if err != nil {
			_, d.Error = mapServiceError(err)
			s.renderPage(w, http.StatusBadRequest, "user_form", d)
			return
		}
		awayDelay = v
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
		AwayMessage: &awayMessage,
		AwayDelay:   &awayDelay,
		AwayNick:    &awayNick,
		Buffextras:  &buffextras,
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
	_, hasTwoFactor := s.svc.(adminapi.BrowserTwoFactor)
	d := userFormData{
		TwoFactorAvailable: hasTwoFactor,
		basePageData:       s.newBaseData(r, "Edit user — Nubbe admin", nav),
		IsNew:              false,
		CanEditPrivileged:  ac.user.Admin,
		Username:           us.Username,
		Nick:               us.Nick,
		Realname:           us.Realname,
		AwayMessage:        us.AwayMessage,
		AwayDelay:          strconv.Itoa(us.AwayDelay),
		AwayNick:           us.AwayNick,
		Buffextras:         us.Buffextras,
		Admin:              us.Admin,
		Enabled:            us.Enabled,
		MaxNetworks:        strconv.Itoa(us.MaxNetworks),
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
	awayMessage := strings.TrimSpace(r.PostForm.Get("away_message"))
	awayDelayRaw := strings.TrimSpace(r.PostForm.Get("away_delay"))
	awayNick := strings.TrimSpace(r.PostForm.Get("away_nick"))
	buffextras := r.PostForm.Get("buffextras") == "on"

	nav := "users"
	if !ac.user.Admin {
		nav = "account"
	}
	_, hasTwoFactor := s.svc.(adminapi.BrowserTwoFactor)
	d := userFormData{
		TwoFactorAvailable: hasTwoFactor,
		basePageData:       s.newBaseData(r, "Edit user — Nubbe admin", nav),
		IsNew:              false,
		CanEditPrivileged:  ac.user.Admin,
		Username:           target,
		Nick:               nick,
		Realname:           realname,
		AwayMessage:        awayMessage,
		AwayDelay:          awayDelayRaw,
		AwayNick:           awayNick,
		Buffextras:         buffextras,
	}

	params := adminapi.UserParams{
		Nick:     &nick,
		Realname: &realname,
	}
	if _, ok := r.PostForm["buffextras_present"]; ok || buffextras {
		params.Buffextras = &buffextras
	}
	if _, ok := r.PostForm["away_message"]; ok {
		params.AwayMessage = &awayMessage
	}
	if _, ok := r.PostForm["away_nick"]; ok {
		params.AwayNick = &awayNick
	}
	if _, ok := r.PostForm["away_delay"]; ok {
		awayDelay := 0
		if awayDelayRaw != "" {
			v, err := adminapi.ParseAwayDelay(awayDelayRaw, false)
			if err != nil {
				_, d.Error = mapServiceError(err)
				s.renderPage(w, http.StatusBadRequest, "user_form", d)
				return
			}
			awayDelay = v
		}
		params.AwayDelay = &awayDelay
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
	IsNew                   bool
	TargetUser              string
	NetworkID               int64
	Name                    string
	Conn                    string
	Host                    string
	Port                    string
	Preset                  string
	Nick                    string
	Username                string
	Realname                string
	HasPass                 bool
	HasConnectCommands      bool
	ConnectCommandsRedacted []string
	PerformError            string
	CertFP                  string
	TLSInsecureSkipVerify   bool
	// Proxy is the SOCKS5 proxy URL, with the password redacted.
	Proxy        string
	AutoAway     bool
	AwayMessage  string
	AwayDelay    string
	AwayNick     string
	Buffextras   string // "", "true", "false"
	Enabled      bool
	ShowAdvanced bool

	// Presets, defaults and policy hints shown on the form.
	Presets            []popularNetwork
	DefaultNick        string
	DefaultAwayMessage string
	DefaultAwayDelay   int
	DefaultAwayNick    string
	DefaultBuffextras  bool
	PlainNote          string
}

// fillNetworkFormHints adds the presets, the user's default nick and the
// upstream-insecure policy note to d.
func (s *server) fillNetworkFormHints(r *http.Request, d *networkFormData) {
	d.Presets = popularNetworks
	u, err := s.svc.GetUser(r.Context(), d.TargetUser)
	if err == nil {
		d.DefaultNick = u.Nick
		if d.DefaultNick == "" {
			d.DefaultNick = u.Username
		}
		d.DefaultAwayMessage = u.AwayMessage
		if d.DefaultAwayMessage == "" {
			d.DefaultAwayMessage = "Auto away"
		}
		d.DefaultAwayDelay = u.AwayDelay
		d.DefaultAwayNick = u.AwayNick
		d.DefaultBuffextras = u.Buffextras
	}
	info, err := s.svc.ServerInfo(r.Context())
	if err != nil {
		return
	}
	switch info.UpstreamTLSPolicy {
	case "deny":
		d.PlainNote = "This server doesn't allow unencrypted connections."
	case "admin-only":
		if u == nil || !u.Admin {
			d.PlainNote = "On this server only admins can add unencrypted connections."
		}
	}
}

// parseNetworkForm reads the network form. It returns the form data to
// redisplay and the parameters to save; err is a message for the user.
func parseNetworkForm(r *http.Request) (networkFormData, adminapi.NetworkParams, error) {
	f := r.PostForm
	d := networkFormData{
		Name:                  strings.TrimSpace(f.Get("name")),
		Conn:                  f.Get("conn"),
		Host:                  strings.TrimSpace(f.Get("host")),
		Port:                  strings.TrimSpace(f.Get("port")),
		Preset:                f.Get("preset"),
		Nick:                  strings.TrimSpace(f.Get("nick")),
		Username:              strings.TrimSpace(f.Get("username")),
		Realname:              strings.TrimSpace(f.Get("realname")),
		CertFP:                strings.TrimSpace(f.Get("certfp")),
		TLSInsecureSkipVerify: f.Get("tls_insecure_skip_verify") == "on",
		Proxy:                 strings.TrimSpace(f.Get("proxy")),
		AutoAway:              f.Get("auto_away") == "on",
		AwayMessage:           strings.TrimSpace(f.Get("away_message")),
		AwayDelay:             strings.TrimSpace(f.Get("away_delay")),
		AwayNick:              strings.TrimSpace(f.Get("away_nick")),
		Buffextras:            strings.TrimSpace(f.Get("buffextras")),
		Enabled:               f.Get("enabled") == "on",
	}
	if d.Conn != connPlain && d.Conn != connUnix {
		d.Conn = connTLS
	}
	rawCommands := f.Get("connect_commands")
	d.ShowAdvanced = rawCommands != "" || d.CertFP != "" || d.TLSInsecureSkipVerify || d.Proxy != "" ||
		d.AwayMessage != "" || d.AwayNick != "" || (d.AwayDelay != "" && d.AwayDelay != "-1") ||
		d.Buffextras != ""

	// A preset fills in whatever the user left empty, so the form also
	// works without JavaScript.
	if pn := findPopularNetwork(d.Preset); pn != nil && d.Host == "" {
		d.Host, d.Port, d.Conn = pn.Host, pn.Port, pn.Conn
		if d.Name == "" {
			d.Name = pn.Name
		}
	}

	var addr string
	if raw := strings.TrimSpace(f.Get("addr")); raw != "" && d.Host == "" {
		// Raw address, as older forms and scripts post it.
		addr = raw
		d.Conn, d.Host, d.Port = splitNetworkAddr(raw)
	} else {
		var err error
		if addr, err = joinNetworkAddr(d.Conn, d.Host, d.Port); err != nil {
			return d, adminapi.NetworkParams{}, err
		}
	}

	cmds := parseConnectCommands(rawCommands)
	params := adminapi.NetworkParams{
		Name:                  &d.Name,
		Addr:                  &addr,
		Nick:                  &d.Nick,
		Username:              &d.Username,
		Realname:              &d.Realname,
		CertFP:                &d.CertFP,
		TLSInsecureSkipVerify: &d.TLSInsecureSkipVerify,
		AutoAway:              &d.AutoAway,
		Enabled:               &d.Enabled,
	}
	// Forms and scripts that don't post the field keep the saved proxy.
	if _, ok := f["proxy"]; ok {
		params.Proxy = &d.Proxy
	}
	if _, ok := f["away_message"]; ok {
		params.AwayMessage = &d.AwayMessage
	}
	if _, ok := f["away_nick"]; ok {
		params.AwayNick = &d.AwayNick
	}
	if _, ok := f["away_delay"]; ok {
		delay := -1
		if d.AwayDelay != "" {
			v, err := adminapi.ParseAwayDelay(d.AwayDelay, true)
			if err != nil {
				_, msg := mapServiceError(err)
				return d, adminapi.NetworkParams{}, errors.New(msg)
			}
			delay = v
		}
		params.AwayDelay = &delay
	}
	if _, ok := f["buffextras"]; ok {
		switch d.Buffextras {
		case "", "inherit":
			params.ClearBuffextras = true
		case "true":
			t := true
			params.Buffextras = &t
		case "false":
			fl := false
			params.Buffextras = &fl
		default:
			return d, adminapi.NetworkParams{}, errors.New("Invalid buffextras value.")
		}
	}
	if f.Get("clear_connect_commands") == "on" {
		params.ConnectCommands = new([]string)
	} else if len(cmds) > 0 {
		params.ConnectCommands = &cmds
	}
	return d, params, nil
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
		Conn:         connTLS,
		AutoAway:     true,
		AwayDelay:    "-1",
		Enabled:      true,
	}
	s.fillNetworkFormHints(r, &d)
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

	nav := "users"
	if target == ac.user.Username {
		nav = "networks"
	}
	d, params, formErr := parseNetworkForm(r)
	pass := r.PostForm.Get("pass")
	params.Pass = &pass
	showForm := func(msg string) {
		d.basePageData = s.newBaseData(r, "New network — Nubbe admin", nav)
		d.IsNew = true
		d.TargetUser = target
		d.Error = msg
		s.fillNetworkFormHints(r, &d)
		s.renderPage(w, http.StatusBadRequest, "network_form", d)
	}
	if formErr != nil {
		showForm(formErr.Error())
		return
	}

	if _, err := s.svc.CreateNetwork(r.Context(), target, params); err != nil {
		if errors.Is(err, adminapi.ErrInvalid) {
			_, msg := mapServiceError(err)
			showForm(msg)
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
		basePageData:            s.newBaseData(r, "Edit network — Nubbe admin", nav),
		IsNew:                   false,
		TargetUser:              target,
		NetworkID:               ns.ID,
		Name:                    ns.Name,
		Nick:                    ns.Nick,
		Username:                ns.Username,
		Realname:                ns.Realname,
		HasPass:                 ns.HasPass,
		HasConnectCommands:      ns.HasConnectCommands,
		ConnectCommandsRedacted: ns.ConnectCommandsRedacted,
		CertFP:                  ns.CertFP,
		TLSInsecureSkipVerify:   ns.TLSInsecureSkipVerify,
		Proxy:                   ns.Proxy,
		AutoAway:                ns.AutoAway,
		AwayMessage:             ns.AwayMessage,
		AwayDelay:               strconv.Itoa(ns.AwayDelay),
		AwayNick:                ns.AwayNick,
		Buffextras:              formatTriStateBool(ns.Buffextras),
		Enabled:                 ns.Enabled,
	}
	d.Conn, d.Host, d.Port = splitNetworkAddr(ns.Addr)
	d.ShowAdvanced = d.HasConnectCommands || d.CertFP != "" || d.TLSInsecureSkipVerify || d.Proxy != "" ||
		d.AwayMessage != "" || d.AwayNick != "" || ns.AwayDelay >= 0 || ns.Buffextras != nil
	s.fillNetworkFormHints(r, &d)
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

	nav := "users"
	if target == ac.user.Username {
		nav = "networks"
	}
	d, params, formErr := parseNetworkForm(r)
	if r.PostForm.Get("clear_pass") == "on" {
		empty := ""
		params.Pass = &empty
	} else if pass := r.PostForm.Get("pass"); pass != "" {
		params.Pass = &pass
	}
	showForm := func(msg string) {
		d.basePageData = s.newBaseData(r, "Edit network — Nubbe admin", nav)
		d.TargetUser = target
		d.NetworkID = id
		d.Error = msg
		if ns, err := s.svc.GetNetwork(r.Context(), target, id); err == nil {
			d.HasPass = ns.HasPass
			d.HasConnectCommands = ns.HasConnectCommands
			d.ConnectCommandsRedacted = ns.ConnectCommandsRedacted
			d.ShowAdvanced = d.ShowAdvanced || d.HasConnectCommands
		}
		s.fillNetworkFormHints(r, &d)
		s.renderPage(w, http.StatusBadRequest, "network_form", d)
	}
	if formErr != nil {
		showForm(formErr.Error())
		return
	}

	if err := s.svc.UpdateNetwork(r.Context(), target, id, params); err != nil {
		if errors.Is(err, adminapi.ErrInvalid) {
			_, msg := mapServiceError(err)
			showForm(msg)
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
