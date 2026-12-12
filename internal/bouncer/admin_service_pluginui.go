package bouncer

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/plugin"
)

// Plugin panels and actions (ZNC: module web pages). The web admin UI, the
// JSON API, nubbectl and BouncerServ "plugin ui/run" go through these methods.

// pluginUIRequest checks the plugin and resolves the scope given by username
// and networkID into a plugin.UIRequest: username "" is the server-wide
// scope, networkID 0 the user-wide scope, otherwise one of the user's
// networks.
func (s *adminService) pluginUIRequest(ctx context.Context, username string, networkID int64, name string) (*plugin.Manager, plugin.UIRequest, error) {
	m := s.srv.pluginManager()
	infos := m.PluginInfos()
	if len(infos) == 0 {
		return nil, plugin.UIRequest{}, errNoPlugins
	}
	if !slices.ContainsFunc(infos, func(info plugin.Info) bool { return info.Name == name }) {
		return nil, plugin.UIRequest{}, fmt.Errorf("unknown plugin %q: %w", name, adminapi.ErrNotFound)
	}
	if username == "" {
		if networkID != 0 {
			return nil, plugin.UIRequest{}, adminapi.InvalidError("the server scope has no network")
		}
		return m, plugin.UIRequest{Scope: plugin.ScopeServer, Admin: true}, nil
	}

	network, err := s.userPluginScope(ctx, username, networkID)
	if err != nil {
		return nil, plugin.UIRequest{}, err
	}
	record, err := s.getUserRecord(ctx, username)
	if err != nil {
		return nil, plugin.UIRequest{}, err
	}
	// Warm the settings cache: plugins check enablement against it.
	if _, _, err := s.srv.pluginData.resolve(username, network); err != nil {
		return nil, plugin.UIRequest{}, err
	}
	req := plugin.UIRequest{
		Scope:   plugin.ScopeUser,
		User:    username,
		Network: network,
		// The caller is the user or an administrator acting for them: report
		// the target user's own privileges, never more.
		Admin: record.Admin,
	}
	if networkID != 0 {
		req.Scope = plugin.ScopeNetwork
	}
	return m, req, nil
}

// pluginUIError maps plugin manager and plugin errors to adminapi errors.
// Plugin errors carry user-facing messages.
func pluginUIError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, plugin.ErrUnknownAction) {
		return fmt.Errorf("%v: %w", err, adminapi.ErrNotFound)
	}
	return adminapi.InvalidError(err.Error())
}

func (s *adminService) GetPluginUI(ctx context.Context, username string, networkID int64, name string) (*adminapi.PluginUI, error) {
	m, req, err := s.pluginUIRequest(ctx, username, networkID, name)
	if err != nil {
		return nil, err
	}
	panels, actions, err := m.PluginUI(ctx, name, req)
	if err != nil {
		return nil, pluginUIError(ctx, err)
	}
	out := &adminapi.PluginUI{}
	for _, p := range panels {
		out.Panels = append(out.Panels, pluginPanelToAPI(p))
	}
	for _, a := range actions {
		out.Actions = append(out.Actions, pluginActionToAPI(a))
	}
	return out, nil
}

func (s *adminService) RunPluginAction(ctx context.Context, username string, networkID int64, name, action string, values map[string]string) (_ string, auditErr error) {
	defer func() { s.recordAudit(ctx, "plugin.action", username+"/"+name, auditErr) }()
	m, req, err := s.pluginUIRequest(ctx, username, networkID, name)
	if err != nil {
		return "", err
	}
	req.Values = maps.Clone(values)
	res, err := m.RunAction(ctx, name, action, req)
	if err != nil {
		return "", pluginUIError(ctx, err)
	}
	return res.Message, nil
}

func pluginPanelToAPI(p plugin.Panel) adminapi.PluginPanel {
	out := adminapi.PluginPanel{
		Key:     p.Key,
		Title:   p.Title,
		Help:    p.Help,
		Columns: slices.Clone(p.Columns),
		Empty:   p.Empty,
	}
	for _, row := range p.Rows {
		r := adminapi.PluginPanelRow{Cells: slices.Clone(row.Cells)}
		for _, ra := range row.Actions {
			r.Actions = append(r.Actions, adminapi.PluginRowAction{
				Action: ra.Action,
				Label:  ra.Label,
				Values: maps.Clone(ra.Values),
			})
		}
		out.Rows = append(out.Rows, r)
	}
	return out
}

func pluginActionToAPI(a plugin.Action) adminapi.PluginAction {
	out := adminapi.PluginAction{
		Key:       a.Key,
		LegacyKey: a.LegacyKey,
		Label:     a.Label,
		Help:      a.Help,
		Scope:     string(a.Scope),
		Confirm:   a.Confirm,
		Danger:    a.Danger,
	}
	for _, f := range a.Fields {
		st := pluginSettingFromDecl(f)
		st.Scope = ""
		if st.Type == "" {
			st.Type = string(plugin.SettingText)
		}
		if f.Type == plugin.SettingSecret {
			// Secret fields are never prefilled.
			st.Default = ""
		}
		out.Fields = append(out.Fields, st)
	}
	return out
}
