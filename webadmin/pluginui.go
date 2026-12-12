package webadmin

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

// Plugin panels and actions (ZNC: module web pages). Panels and actions are
// rendered by the "plugin_ui" partial on each plugin card of the per-user
// plugin pages and on the admin page /server/plugins/{name}.

func init() {
	registerPage("server_plugin", "templates/server_nav.html", "templates/server_plugin.html", "templates/plugin_ui.html")
	registerPage("plugin_ui_confirm", "templates/plugin_ui_confirm.html")
}

// registerPluginUIRoutes registers the web routes of the pluginui area.
func (s *server) registerPluginUIRoutes() {
	for _, base := range []string{"/users/{username}/plugins", "/users/{username}/networks/{id}/plugins"} {
		s.mux.Handle("POST "+base+"/{plugin}/actions/{action}", s.requireAuth(http.HandlerFunc(s.handleUserPluginActionPost)))
	}
	s.mux.Handle("GET /server/plugins/{plugin}", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleServerPluginPage))))
	s.mux.Handle("POST /server/plugins/{plugin}/actions/{action}", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleServerPluginActionPost))))
}

// flashStore keeps one message per session, shown by the next page load.
// Messages come from the server, never from the URL.
type flashStore struct {
	mu sync.Mutex
	m  map[string]flashMessage
}

type flashMessage struct {
	text    string
	isError bool
	expires time.Time
}

const flashTTL = 5 * time.Minute

func (f *flashStore) set(sessionID, text string, isError bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	if f.m == nil {
		f.m = make(map[string]flashMessage)
	}
	if len(f.m) >= 256 {
		for k, v := range f.m {
			if now.After(v.expires) {
				delete(f.m, k)
			}
		}
	}
	f.m[sessionID] = flashMessage{text: text, isError: isError, expires: now.Add(flashTTL)}
}

func (f *flashStore) pop(sessionID string) (flashMessage, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	msg, ok := f.m[sessionID]
	delete(f.m, sessionID)
	if !ok || time.Now().After(msg.expires) {
		return flashMessage{}, false
	}
	return msg, true
}

func (s *server) setFlash(r *http.Request, text string, isError bool) {
	if ac := getAuthContext(r); ac != nil {
		s.flashes.set(ac.session.ID, text, isError)
	}
}

// popFlash moves the session's pending message, if any, into d.
func (s *server) popFlash(r *http.Request, d *basePageData) {
	ac := getAuthContext(r)
	if ac == nil {
		return
	}
	if msg, ok := s.flashes.pop(ac.session.ID); ok {
		if msg.isError {
			d.Error = msg.text
		} else {
			d.Flash = msg.text
		}
	}
}

const actionFieldPrefix = "field."

type pluginFieldView struct {
	adminapi.PluginSetting
	ID      string
	Name    string
	Label   string
	Checked bool
	Options []pluginOptionView
}

type pluginActionView struct {
	adminapi.PluginAction
	ID     string
	Label  string
	Path   string
	Fields []pluginFieldView
}

type pluginRowActionView struct {
	Label  string
	Path   string
	Danger bool
	Values []attrPair
}

type pluginPanelRowView struct {
	Cells   []string
	Actions []pluginRowActionView
}

type pluginPanelView struct {
	adminapi.PluginPanel
	HasActions bool
	Rows       []pluginPanelRowView
}

// pluginUIView is the data of the "plugin_ui" partial.
type pluginUIView struct {
	CSRFToken string
	Panels    []pluginPanelView
	Actions   []pluginActionView
	// Error is shown instead of panels and actions that failed to load.
	Error string
}

func (v *pluginUIView) Empty() bool {
	return v == nil || (len(v.Panels) == 0 && len(v.Actions) == 0 && v.Error == "")
}

func actionLabel(a adminapi.PluginAction) string {
	if a.Label != "" {
		return a.Label
	}
	return a.Key
}

// newPluginUIView builds the partial's data. actionsBase is the path (without
// the URL prefix) under which actions are posted.
func newPluginUIView(ui *adminapi.PluginUI, plugin, actionsBase, csrf string) *pluginUIView {
	v := &pluginUIView{CSRFToken: csrf}
	actions := make(map[string]adminapi.PluginAction, len(ui.Actions))
	actionPath := func(key string) string {
		return actionsBase + "/" + url.PathEscape(key)
	}
	for _, a := range ui.Actions {
		actions[a.Key] = a
		av := pluginActionView{
			PluginAction: a,
			ID:           "pa-" + plugin + "-" + a.Key,
			Label:        actionLabel(a),
			Path:         actionPath(a.Key),
		}
		for _, f := range a.Fields {
			fv := pluginFieldView{
				PluginSetting: f,
				ID:            av.ID + "-" + f.Key,
				Name:          actionFieldPrefix + f.Key,
				Label:         f.Label,
			}
			if fv.Label == "" {
				fv.Label = f.Key
			}
			switch f.Type {
			case "secret":
				fv.Default = "" // never prefilled
			case "bool":
				fv.Checked = f.Default == "true"
			case "select":
				def := "—"
				if f.Default != "" {
					def = "Default (" + f.Default + ")"
				}
				fv.Options = append(fv.Options, pluginOptionView{Value: "", Label: def, Selected: true})
				for _, o := range f.Options {
					fv.Options = append(fv.Options, pluginOptionView{Value: o, Label: o})
				}
			}
			av.Fields = append(av.Fields, fv)
		}
		v.Actions = append(v.Actions, av)
	}
	for _, p := range ui.Panels {
		pv := pluginPanelView{PluginPanel: p}
		for _, row := range p.Rows {
			rv := pluginPanelRowView{Cells: row.Cells}
			for _, ra := range row.Actions {
				a, ok := actions[ra.Action]
				if !ok {
					continue
				}
				label := ra.Label
				if label == "" {
					label = actionLabel(a)
				}
				rav := pluginRowActionView{Label: label, Path: actionPath(a.Key), Danger: a.Danger}
				for _, k := range slices.Sorted(maps.Keys(ra.Values)) {
					rav.Values = append(rav.Values, attrPair{Key: actionFieldPrefix + k, Val: ra.Values[k]})
				}
				rv.Actions = append(rv.Actions, rav)
				pv.HasActions = true
			}
			pv.Rows = append(pv.Rows, rv)
		}
		v.Panels = append(v.Panels, pv)
	}
	return v
}

// loadPluginUIView loads the panels and actions of one plugin. Errors the
// user can act on are reported in the view; others are logged.
func (s *server) loadPluginUIView(r *http.Request, user string, networkID int64, plugin, actionsBase string) *pluginUIView {
	ui, err := s.svc.GetPluginUI(r.Context(), user, networkID, plugin)
	csrf := ""
	if ac := getAuthContext(r); ac != nil {
		csrf = ac.session.CSRFToken
	}
	switch {
	case err == nil:
		return newPluginUIView(ui, plugin, actionsBase, csrf)
	case errors.Is(err, adminapi.ErrNotImplemented):
		return nil
	case errors.Is(err, adminapi.ErrInvalid) && !errors.Is(err, adminapi.ErrForbidden):
		return &pluginUIView{Error: err.Error()}
	default:
		s.logger.Error("load plugin panels", "plugin", plugin, "err", err)
		return &pluginUIView{Error: "Could not load the plugin's panels."}
	}
}

// actionValues returns the field values posted for an action.
func actionValues(form url.Values) map[string]string {
	values := make(map[string]string)
	for k, vs := range form {
		key, ok := strings.CutPrefix(k, actionFieldPrefix)
		if !ok || len(vs) == 0 {
			continue
		}
		// For checkboxes, a hidden "false" field precedes the checkbox.
		values[key] = strings.ReplaceAll(vs[len(vs)-1], "\r\n", "\n")
	}
	return values
}

type pluginConfirmPageData struct {
	basePageData
	Plugin  string
	Action  string
	Confirm string
	Danger  bool
	Path    string
	Return  string
	Values  []attrPair
}

// runPluginAction handles an action POST: it asks for confirmation when the
// action requires it, runs the action and redirects to back with a flash
// message.
func (s *server) runPluginAction(w http.ResponseWriter, r *http.Request, user string, networkID int64, actionsBase, back string) {
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid form submission.")
		return
	}
	plugin, key := r.PathValue("plugin"), r.PathValue("action")
	ctx := r.Context()
	ui, err := s.svc.GetPluginUI(ctx, user, networkID, plugin)
	if err != nil {
		s.finishPluginAction(w, r, back, "", err)
		return
	}
	i := slices.IndexFunc(ui.Actions, func(a adminapi.PluginAction) bool {
		return a.MatchesKey(key)
	})
	if i < 0 {
		s.renderError(w, r, http.StatusNotFound, "Unknown plugin action.")
		return
	}
	action := ui.Actions[i]
	values := actionValues(r.PostForm)

	if action.Confirm != "" && r.PostForm.Get("confirm") != "yes" {
		// Secret values are never echoed back into a confirmation page.
		for _, f := range action.Fields {
			if f.Type == "secret" && values[f.Key] != "" {
				s.finishPluginAction(w, r, back, "", adminapi.InvalidError("Tick the confirmation box to run "+actionLabel(action)+"."))
				return
			}
		}
		d := pluginConfirmPageData{
			basePageData: s.newBaseData(r, "Confirm — Nubbe admin", ""),
			Plugin:       plugin,
			Action:       actionLabel(action),
			Confirm:      action.Confirm,
			Danger:       action.Danger,
			Path:         actionsBase + "/" + url.PathEscape(key),
			Return:       back,
		}
		for _, k := range slices.Sorted(maps.Keys(values)) {
			d.Values = append(d.Values, attrPair{Key: actionFieldPrefix + k, Val: values[k]})
		}
		s.renderPage(w, http.StatusOK, "plugin_ui_confirm", d)
		return
	}

	msg, err := s.svc.RunPluginAction(ctx, user, networkID, plugin, action.Key, values)
	if err == nil && msg == "" {
		msg = actionLabel(action) + ": done."
	}
	s.finishPluginAction(w, r, back, msg, err)
}

// finishPluginAction redirects to back with the result or a user-facing
// error as flash message; other errors are rendered as error pages.
func (s *server) finishPluginAction(w http.ResponseWriter, r *http.Request, back, msg string, err error) {
	if err != nil {
		if !errors.Is(err, adminapi.ErrInvalid) || errors.Is(err, adminapi.ErrForbidden) {
			s.handleServiceError(w, r, err)
			return
		}
		_, text := mapServiceError(err)
		s.setFlash(r, text, true)
	} else {
		s.setFlash(r, msg, false)
	}
	http.Redirect(w, r, s.url(back), http.StatusSeeOther)
}

func (s *server) handleUserPluginActionPost(w http.ResponseWriter, r *http.Request) {
	user, networkID, ok := s.pluginScope(w, r)
	if !ok {
		return
	}
	plugin := r.PathValue("plugin")
	base := pluginsBasePath(user, networkID)
	s.runPluginAction(w, r, user, networkID, base+"/"+url.PathEscape(plugin)+"/actions", base+"#plugin-"+url.PathEscape(plugin))
}

func serverPluginPath(plugin string) string {
	return "/server/plugins/" + url.PathEscape(plugin)
}

func (s *server) handleServerPluginActionPost(w http.ResponseWriter, r *http.Request) {
	back := serverPluginPath(r.PathValue("plugin"))
	s.runPluginAction(w, r, "", 0, back+"/actions", back)
}

type serverPluginPageData struct {
	basePageData
	Tab    string
	Plugin string
	Info   *adminapi.PluginInfo
	UI     *pluginUIView
}

func (s *server) handleServerPluginPage(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("plugin")
	ctx := r.Context()
	d := serverPluginPageData{
		basePageData: s.newBaseData(r, fmt.Sprintf("Plugin %s — Nubbe admin", name), "server"),
		Tab:          "plugins",
		Plugin:       name,
	}
	if plugins, err := s.svc.ListPlugins(ctx); err == nil {
		if i := slices.IndexFunc(plugins, func(p adminapi.PluginInfo) bool { return p.Name == name }); i >= 0 {
			d.Info = &plugins[i]
		}
	}
	ui, err := s.svc.GetPluginUI(ctx, "", 0, name)
	switch {
	case err == nil:
		d.UI = newPluginUIView(ui, name, serverPluginPath(name)+"/actions", d.CSRFToken)
	case errors.Is(err, adminapi.ErrNotFound), errors.Is(err, adminapi.ErrForbidden):
		s.handleServiceError(w, r, err)
		return
	case errors.Is(err, adminapi.ErrInvalid), errors.Is(err, adminapi.ErrNotImplemented):
		d.UI = &pluginUIView{Error: err.Error()}
	default:
		s.handleServiceError(w, r, err)
		return
	}
	s.popFlash(r, &d.basePageData)
	s.renderPage(w, http.StatusOK, "server_plugin", d)
}
