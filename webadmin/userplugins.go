package webadmin

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/klppl/nubbe/adminapi"
)

func init() {
	registerPage("plugins", "templates/plugins.html", "templates/plugin_ui.html")
}

// registerUserPluginRoutes registers the web routes of the userplugins area:
// per-user plugin pages for the user-wide scope and for each network.
func (s *server) registerUserPluginRoutes() {
	for _, base := range []string{"/users/{username}/plugins", "/users/{username}/networks/{id}/plugins"} {
		s.mux.Handle("GET "+base, s.requireAuth(http.HandlerFunc(s.handlePluginsPage)))
		s.mux.Handle("POST "+base+"/{plugin}/enabled", s.requireAuth(http.HandlerFunc(s.handlePluginEnabledPost)))
		s.mux.Handle("POST "+base+"/{plugin}/settings", s.requireAuth(http.HandlerFunc(s.handlePluginSettingsPost)))
		s.mux.Handle("POST "+base+"/{plugin}/clear", s.requireAuth(http.HandlerFunc(s.handlePluginClearPost)))
	}
}

type pluginOptionView struct {
	Value    string
	Label    string
	Selected bool
}

type pluginSettingView struct {
	adminapi.UserPluginSetting
	ID    string
	Label string
	// Checked is the effective value of a bool setting.
	Checked bool
	// Options are the choices of a select setting, "" being the default.
	Options []pluginOptionView
}

type pluginView struct {
	adminapi.UserPlugin
	// State is the value of the state selector: inherit, enabled or disabled.
	State        string
	InheritLabel string
	Settings     []pluginSettingView
	// UI holds the plugin's panels and actions (nil if disabled).
	UI *pluginUIView
}

type pluginsPageData struct {
	basePageData
	TargetUser  string
	NetworkID   int64
	NetworkName string
	// BasePath is the page path, without the URL prefix.
	BasePath string
	Plugins  []pluginView
	// Notice explains why no plugins are shown.
	Notice string
	// Networks links to the per-network plugin pages (user-wide page only).
	Networks []adminapi.NetworkStatus
}

// pluginScope authorizes the request and returns the target user and
// network ID (0 for the user-wide scope).
func (s *server) pluginScope(w http.ResponseWriter, r *http.Request) (string, int64, bool) {
	user := r.PathValue("username")
	if !canAccessUser(getAuthContext(r).user, user) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to manage this account.")
		return "", 0, false
	}
	raw := r.PathValue("id")
	if raw == "" {
		return user, 0, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		s.renderError(w, r, http.StatusBadRequest, "Invalid network ID.")
		return "", 0, false
	}
	return user, id, true
}

func pluginsBasePath(user string, networkID int64) string {
	if networkID == 0 {
		return "/users/" + url.PathEscape(user) + "/plugins"
	}
	return fmt.Sprintf("/users/%s/networks/%d/plugins", url.PathEscape(user), networkID)
}

func stateWord(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}

func newPluginView(p adminapi.UserPlugin, inherited bool, networkID int64) pluginView {
	v := pluginView{UserPlugin: p, State: "inherit"}
	if p.EnabledOverride != nil {
		v.State = stateWord(*p.EnabledOverride)
	}
	if networkID == 0 {
		v.InheritLabel = "Default (" + stateWord(inherited) + ")"
	} else {
		v.InheritLabel = "Same as all networks (" + stateWord(inherited) + ")"
	}
	for _, st := range p.Settings {
		sv := pluginSettingView{
			UserPluginSetting: st,
			ID:                "plugin-" + p.Name + "-" + st.Key,
			Label:             st.Label,
		}
		if sv.Label == "" {
			sv.Label = st.Key
		}
		effective := st.Default
		if st.IsSet {
			effective = st.Value
		}
		switch st.Type {
		case "bool":
			sv.Checked = effective == "true"
		case "select":
			def := "Default"
			if st.Default != "" {
				def += " (" + st.Default + ")"
			}
			sv.Options = append(sv.Options, pluginOptionView{Value: "", Label: def, Selected: !st.IsSet})
			for _, o := range st.Options {
				sv.Options = append(sv.Options, pluginOptionView{Value: o, Label: o, Selected: st.IsSet && st.Value == o})
			}
		}
		v.Settings = append(v.Settings, sv)
	}
	return v
}

// loadPluginsPage builds the page data. Validation errors from the service
// (e.g. no plugins loaded) are shown on the page rather than as an error.
func (s *server) loadPluginsPage(r *http.Request, user string, networkID int64) (*pluginsPageData, error) {
	ctx := r.Context()
	title, nav := "Plugins — Nubbe admin", "plugins"
	d := &pluginsPageData{TargetUser: user, NetworkID: networkID, BasePath: pluginsBasePath(user, networkID)}
	if networkID != 0 {
		net, err := s.svc.GetNetwork(ctx, user, networkID)
		if err != nil {
			return nil, err
		}
		d.NetworkName = net.Name
		title, nav = "Network plugins — Nubbe admin", "networks"
	}
	d.basePageData = s.newBaseData(r, title, nav)
	if networkID == 0 {
		// Best effort: the links are a convenience.
		if nets, err := s.svc.ListNetworks(ctx, user); err == nil {
			d.Networks = nets
		}
	}

	plugins, err := s.svc.ListUserPlugins(ctx, user, networkID)
	if errors.Is(err, adminapi.ErrInvalid) || errors.Is(err, adminapi.ErrNotImplemented) {
		d.Notice = err.Error()
		return d, nil
	} else if err != nil {
		return nil, err
	}
	if len(plugins) == 0 {
		d.Notice = "No per-user plugins are loaded on this server."
		return d, nil
	}
	// The inherited state of a network is the user-wide state.
	inherited := make(map[string]bool, len(plugins))
	if networkID != 0 {
		userPlugins, err := s.svc.ListUserPlugins(ctx, user, 0)
		if err != nil {
			return nil, err
		}
		for _, p := range userPlugins {
			inherited[p.Name] = p.Enabled
		}
	} else {
		for _, p := range plugins {
			inherited[p.Name] = !p.OptIn
		}
	}
	for _, p := range plugins {
		v := newPluginView(p, inherited[p.Name], networkID)
		if p.Enabled {
			actionsBase := d.BasePath + "/" + url.PathEscape(p.Name) + "/actions"
			v.UI = s.loadPluginUIView(r, user, networkID, p.Name, actionsBase)
		}
		d.Plugins = append(d.Plugins, v)
	}
	return d, nil
}

func (s *server) renderPluginsPage(w http.ResponseWriter, r *http.Request, user string, networkID int64, status int, errMsg string) {
	d, err := s.loadPluginsPage(r, user, networkID)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	d.Error = errMsg
	if r.Method == http.MethodGet {
		if r.URL.Query().Get("saved") != "" {
			d.Flash = "Plugin settings saved."
		}
		s.popFlash(r, &d.basePageData)
	}
	s.renderPage(w, status, "plugins", d)
}

func (s *server) handlePluginsPage(w http.ResponseWriter, r *http.Request) {
	user, networkID, ok := s.pluginScope(w, r)
	if !ok {
		return
	}
	s.renderPluginsPage(w, r, user, networkID, http.StatusOK, "")
}

// finishPluginPost redirects back to the page, or re-renders it with the
// validation error.
func (s *server) finishPluginPost(w http.ResponseWriter, r *http.Request, user string, networkID int64, err error) {
	if err == nil {
		http.Redirect(w, r, s.url(pluginsBasePath(user, networkID)+"?saved=1"), http.StatusSeeOther)
		return
	}
	if errors.Is(err, adminapi.ErrInvalid) && !errors.Is(err, adminapi.ErrForbidden) {
		s.renderPluginsPage(w, r, user, networkID, http.StatusBadRequest, err.Error())
		return
	}
	s.handleServiceError(w, r, err)
}

func (s *server) parsePluginPost(w http.ResponseWriter, r *http.Request) (string, int64, bool) {
	user, networkID, ok := s.pluginScope(w, r)
	if !ok {
		return "", 0, false
	}
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid form submission.")
		return "", 0, false
	}
	return user, networkID, true
}

func (s *server) handlePluginEnabledPost(w http.ResponseWriter, r *http.Request) {
	user, networkID, ok := s.parsePluginPost(w, r)
	if !ok {
		return
	}
	var enabled *bool
	switch r.PostForm.Get("state") {
	case "inherit":
	case "enabled", "disabled":
		b := r.PostForm.Get("state") == "enabled"
		enabled = &b
	default:
		s.renderError(w, r, http.StatusBadRequest, "Invalid plugin state.")
		return
	}
	err := s.svc.SetUserPluginEnabled(r.Context(), user, networkID, r.PathValue("plugin"), enabled)
	s.finishPluginPost(w, r, user, networkID, err)
}

const settingFieldPrefix = "setting."

// changedPluginSettings returns the settings changed by the form. Untouched
// fields are left out, so that settings keep following their defaults.
func changedPluginSettings(p *adminapi.UserPlugin, form url.Values) map[string]string {
	values := make(map[string]string)
	for _, st := range p.Settings {
		submitted, ok := form[settingFieldPrefix+st.Key]
		if !ok && st.LegacyKey != "" {
			submitted, ok = form[settingFieldPrefix+st.LegacyKey]
		}
		if !ok || len(submitted) == 0 {
			continue
		}
		// For checkboxes, a hidden "false" field precedes the checkbox.
		v := submitted[len(submitted)-1]
		switch st.Type {
		case "secret":
			// Write-only: an empty field keeps the stored value.
			if v != "" {
				values[st.Key] = v
			}
			continue
		case "bool":
			effective := st.Default == "true"
			if st.IsSet {
				effective = st.Value == "true"
			}
			if (v == "true") != effective {
				values[st.Key] = v
			}
			continue
		case "list":
			v = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n"))
		}
		if (!st.IsSet && v == "") || (st.IsSet && v == st.Value) {
			continue
		}
		values[st.Key] = v
	}
	return values
}

func (s *server) findUserPlugin(r *http.Request, user string, networkID int64) (*adminapi.UserPlugin, error) {
	plugins, err := s.svc.ListUserPlugins(r.Context(), user, networkID)
	if err != nil {
		return nil, err
	}
	name := r.PathValue("plugin")
	for i := range plugins {
		if plugins[i].Name == name {
			return &plugins[i], nil
		}
	}
	return nil, fmt.Errorf("unknown plugin %q: %w", name, adminapi.ErrNotFound)
}

func (s *server) handlePluginSettingsPost(w http.ResponseWriter, r *http.Request) {
	user, networkID, ok := s.parsePluginPost(w, r)
	if !ok {
		return
	}
	p, err := s.findUserPlugin(r, user, networkID)
	if err != nil {
		s.finishPluginPost(w, r, user, networkID, err)
		return
	}
	values := changedPluginSettings(p, r.PostForm)
	if len(values) > 0 {
		err = s.svc.SetUserPluginSettings(r.Context(), user, networkID, p.Name, values)
	}
	s.finishPluginPost(w, r, user, networkID, err)
}

func (s *server) handlePluginClearPost(w http.ResponseWriter, r *http.Request) {
	user, networkID, ok := s.parsePluginPost(w, r)
	if !ok {
		return
	}
	key := r.PostForm.Get("key")
	if key == "" {
		s.renderError(w, r, http.StatusBadRequest, "Missing setting.")
		return
	}
	err := s.svc.SetUserPluginSettings(r.Context(), user, networkID, r.PathValue("plugin"), map[string]string{key: ""})
	s.finishPluginPost(w, r, user, networkID, err)
}
