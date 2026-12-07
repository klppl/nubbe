package memory

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/klppl/nubbe/adminapi"
)

// PluginUIDecl declares fake panels and actions of one plugin for one scope
// ("server", "user" or "network"), served by GetPluginUI and
// RunPluginAction.
type PluginUIDecl struct {
	Plugin  string
	Scope   string
	Panels  []adminapi.PluginPanel
	Actions []adminapi.PluginAction // Scope is set from the declaration
	// Run, if set, runs an action after field validation and returns its
	// message. By default actions succeed with "<label>: done.".
	Run func(username string, networkID int64, action string, values map[string]string) (string, error)
}

// PluginActionRun records a successful RunPluginAction call.
type PluginActionRun struct {
	Username  string
	NetworkID int64
	Plugin    string
	Action    string
	Values    map[string]string
}

type pluginUIKey struct {
	plugin string
	scope  string
}

// SetPluginUI declares (or replaces) the panels and actions of a plugin for
// one scope. The plugin is known to GetPluginUI even when it has no
// PluginDecl.
func (s *Service) SetPluginUI(d PluginUIDecl) {
	d.Panels = clonePanels(d.Panels)
	d.Actions = cloneActions(d.Actions, d.Scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pluginUIs == nil {
		s.pluginUIs = make(map[pluginUIKey]*PluginUIDecl)
	}
	s.pluginUIs[pluginUIKey{d.Plugin, d.Scope}] = &d
}

// PluginActionRuns returns the successful action runs, oldest first.
func (s *Service) PluginActionRuns() []PluginActionRun {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PluginActionRun, len(s.actionRuns))
	for i, r := range s.actionRuns {
		r.Values = maps.Clone(r.Values)
		out[i] = r
	}
	return out
}

func clonePanels(panels []adminapi.PluginPanel) []adminapi.PluginPanel {
	out := slices.Clone(panels)
	for i := range out {
		p := &out[i]
		p.Columns = slices.Clone(p.Columns)
		p.Rows = slices.Clone(p.Rows)
		for j := range p.Rows {
			r := &p.Rows[j]
			r.Cells = slices.Clone(r.Cells)
			r.Actions = slices.Clone(r.Actions)
			for k := range r.Actions {
				r.Actions[k].Values = maps.Clone(r.Actions[k].Values)
			}
		}
	}
	return out
}

func cloneActions(actions []adminapi.PluginAction, scope string) []adminapi.PluginAction {
	out := slices.Clone(actions)
	for i := range out {
		a := &out[i]
		a.Scope = scope
		a.Fields = slices.Clone(a.Fields)
		for j := range a.Fields {
			f := &a.Fields[j]
			f.Options = slices.Clone(f.Options)
			f.Scope = ""
			if f.Type == "" {
				f.Type = "text"
			}
			if f.Type == "secret" {
				f.Default = ""
			}
		}
	}
	return out
}

// pluginUIScope checks the plugin, user, network and enablement and returns
// the scope name. It must be called with s.mu held.
func (s *Service) pluginUIScope(ctx context.Context, username string, networkID int64, plugin string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	known := false
	for k := range s.pluginUIs {
		known = known || k.plugin == plugin
	}
	d, _ := s.findPluginDecl(plugin)
	if !known && d == nil {
		if len(s.userPlugins) == 0 && len(s.pluginUIs) == 0 {
			return "", adminapi.InvalidError("no plugins are loaded on this server")
		}
		return "", fmt.Errorf("unknown plugin %q: %w", plugin, adminapi.ErrNotFound)
	}
	if username == "" {
		if networkID != 0 {
			return "", adminapi.InvalidError("the server scope has no network")
		}
		return "server", nil
	}
	u := s.users[username]
	if u == nil || networkID < 0 || (networkID != 0 && u.networks[networkID] == nil) {
		return "", adminapi.ErrNotFound
	}
	if d != nil && !s.pluginEnabled(username, networkID, d) {
		return "", adminapi.InvalidError(fmt.Sprintf("plugin %q is not enabled", plugin))
	}
	return scopeName(networkID), nil
}

func (s *Service) GetPluginUI(ctx context.Context, username string, networkID int64, plugin string) (*adminapi.PluginUI, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	scope, err := s.pluginUIScope(ctx, username, networkID, plugin)
	if err != nil {
		return nil, err
	}
	ui := &adminapi.PluginUI{}
	if d := s.pluginUIs[pluginUIKey{plugin, scope}]; d != nil {
		ui.Panels = clonePanels(d.Panels)
		ui.Actions = cloneActions(d.Actions, scope)
	}
	return ui, nil
}

func (s *Service) RunPluginAction(ctx context.Context, username string, networkID int64, plugin, action string, values map[string]string) (string, error) {
	s.mu.Lock()
	scope, err := s.pluginUIScope(ctx, username, networkID, plugin)
	if err != nil {
		s.mu.Unlock()
		return "", err
	}
	d := s.pluginUIs[pluginUIKey{plugin, scope}]
	var a *adminapi.PluginAction
	if d != nil {
		if i := slices.IndexFunc(d.Actions, func(a adminapi.PluginAction) bool { return a.Key == action }); i >= 0 {
			a = &d.Actions[i]
		}
	}
	if a == nil {
		s.mu.Unlock()
		return "", fmt.Errorf("unknown action %q for plugin %q: %w", action, plugin, adminapi.ErrNotFound)
	}
	normalized := make(map[string]string, len(a.Fields))
	for _, f := range a.Fields {
		v := values[f.Key]
		if v == "" {
			v = f.Default
		}
		v, err := normalizeValue(f, v)
		if err != nil {
			s.mu.Unlock()
			return "", adminapi.InvalidError(fmt.Sprintf("%s: %v", f.Key, err))
		}
		normalized[f.Key] = v
	}
	for k := range values {
		if _, ok := normalized[k]; !ok {
			s.mu.Unlock()
			return "", adminapi.InvalidError(fmt.Sprintf("unknown field %q", k))
		}
	}
	run, label := d.Run, a.Label
	if label == "" {
		label = a.Key
	}
	s.mu.Unlock()

	msg := label + ": done."
	if run != nil {
		if msg, err = run(username, networkID, action, maps.Clone(normalized)); err != nil {
			return "", adminapi.InvalidError(err.Error())
		}
	}
	s.mu.Lock()
	s.actionRuns = append(s.actionRuns, PluginActionRun{username, networkID, plugin, action, normalized})
	s.mu.Unlock()
	return msg, nil
}
