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

// Per-user plugin management. BouncerServ "plugin ...", the web admin UI and
// the JSON API all go through these methods.

// errNoPlugins is returned when the server runs without plugins.
var errNoPlugins = adminapi.InvalidError("no plugins are loaded on this server yet: an admin can load them under Server → Plugins in the web admin, or with plugin blocks in the config file")

// userPluginScope resolves networkID to the name of one of the user's
// networks ("" for the user-wide scope, networkID 0). It fails with
// adminapi.ErrNotFound for unknown users and networks.
func (s *adminService) userPluginScope(ctx context.Context, username string, networkID int64) (string, error) {
	if networkID < 0 {
		return "", adminapi.ErrNotFound
	}
	if u := s.lookupUser(username); u != nil {
		if networkID == 0 {
			return "", nil
		}
		name, err := adminCall(ctx, s, u, func(ctx context.Context, u *user) (string, error) {
			net := u.getNetworkByID(networkID)
			if net == nil {
				return "", adminapi.ErrNotFound
			}
			return net.GetName(), nil
		})
		if !errors.Is(err, errUserNotRunning) && !errors.Is(err, errUserBusy) {
			return name, err
		}
	}
	record, err := s.getUserRecord(ctx, username)
	if err != nil {
		return "", err
	}
	if networkID == 0 {
		return "", nil
	}
	nets, err := s.srv.db.ListNetworks(ctx, record.ID)
	if err != nil {
		return "", err
	}
	for _, n := range nets {
		if n.ID == networkID {
			return n.GetName(), nil
		}
	}
	return "", adminapi.ErrNotFound
}

func userPluginInfo(manager *plugin.Manager, name string) (plugin.Info, error) {
	infos := manager.PluginInfos()
	if len(infos) == 0 {
		return plugin.Info{}, errNoPlugins
	}
	for _, info := range infos {
		if info.Name == name {
			return info, nil
		}
	}
	return plugin.Info{}, fmt.Errorf("unknown plugin %q: %w", name, adminapi.ErrNotFound)
}

func pluginSettingFromDecl(st plugin.Setting) adminapi.PluginSetting {
	return adminapi.PluginSetting{
		Key:       st.Key,
		LegacyKey: st.LegacyKey,
		Label:     st.Label,
		Help:      st.Help,
		Type:      string(st.Type),
		Scope:     string(st.Scope),
		Options:   slices.Clone(st.Options),
		Default:   st.Default,
	}
}

// settingScope is the plugin.Scope listed and written for networkID.
func settingScope(networkID int64) plugin.Scope {
	if networkID == 0 {
		return plugin.ScopeUser
	}
	return plugin.ScopeNetwork
}

func (s *adminService) ListUserPlugins(ctx context.Context, username string, networkID int64) ([]adminapi.UserPlugin, error) {
	manager := s.srv.pluginManager()
	infos := manager.PluginInfos()
	if len(infos) == 0 {
		return nil, errNoPlugins
	}
	network, err := s.userPluginScope(ctx, username, networkID)
	if err != nil {
		return nil, err
	}
	data := s.srv.pluginData
	// Warm the cache, reloading it if the network is new or was renamed.
	if _, _, err := data.resolve(username, network); err != nil {
		return nil, err
	}

	scope := settingScope(networkID)
	out := make([]adminapi.UserPlugin, 0, len(infos))
	for _, info := range infos {
		if info.ServerOnly {
			continue
		}
		up := adminapi.UserPlugin{
			Name:        info.Name,
			Description: info.Description,
			OptIn:       info.OptIn,
			Enabled:     !info.OptIn,
		}
		if host := manager.HostFor(info.Name); host != nil {
			up.Enabled = host.Enabled(username, network)
		}
		if v, ok := data.get(info.Name, plugin.KindSetting, username, network, plugin.EnabledKey); ok {
			b := v == "true"
			up.EnabledOverride = &b
		}
		for _, st := range info.Settings {
			if st.Scope != scope {
				continue
			}
			ups := adminapi.UserPluginSetting{PluginSetting: pluginSettingFromDecl(st)}
			v, ok := data.get(info.Name, plugin.KindSetting, username, network, st.StorageKey())
			ups.IsSet = ok
			if st.Type != plugin.SettingSecret {
				ups.Value = v
			}
			up.Settings = append(up.Settings, ups)
		}
		out = append(out, up)
	}
	return out, nil
}

func (s *adminService) SetUserPluginEnabled(ctx context.Context, username string, networkID int64, name string, enabled *bool) (auditErr error) {
	defer func() { s.recordAudit(ctx, "plugin.enable", username+"/"+name, auditErr) }()
	info, err := userPluginInfo(s.srv.pluginManager(), name)
	if err != nil {
		return err
	}
	if info.ServerOnly {
		return adminapi.InvalidError(fmt.Sprintf("plugin %q is server-wide and has no per-user settings", name))
	}
	network, err := s.userPluginScope(ctx, username, networkID)
	if err != nil {
		return err
	}
	if enabled == nil {
		return s.srv.pluginData.delete(ctx, name, plugin.KindSetting, username, network, plugin.EnabledKey)
	}
	return s.srv.pluginData.set(ctx, name, plugin.KindSetting, username, network, plugin.EnabledKey, fmt.Sprint(*enabled))
}

func (s *adminService) SetUserPluginSettings(ctx context.Context, username string, networkID int64, name string, values map[string]string) (auditErr error) {
	defer func() { s.recordAudit(ctx, "plugin.settings", username+"/"+name, auditErr) }()
	manager := s.srv.pluginManager()
	info, err := userPluginInfo(manager, name)
	if err != nil {
		return err
	}
	if info.ServerOnly {
		return adminapi.InvalidError(fmt.Sprintf("plugin %q is server-wide and has no per-user settings", name))
	}
	network, err := s.userPluginScope(ctx, username, networkID)
	if err != nil {
		return err
	}

	scope := settingScope(networkID)
	type write struct{ key, value string }
	writes := make([]write, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, key := range slices.Sorted(maps.Keys(values)) {
		i := slices.IndexFunc(info.Settings, func(st plugin.Setting) bool {
			return st.Key == key || st.StorageKey() == key
		})
		if i < 0 {
			return adminapi.InvalidError(fmt.Sprintf("plugin %q has no setting %q", name, key))
		}
		if st := info.Settings[i]; st.Scope != scope {
			if st.Scope == plugin.ScopeNetwork {
				return adminapi.InvalidError(fmt.Sprintf("setting %q is per network: select a network", key))
			}
			return adminapi.InvalidError(fmt.Sprintf("setting %q applies to all networks: set it without a network", key))
		}
		_, v, err := manager.ValidateSetting(name, network, key, values[key])
		if err != nil {
			return adminapi.InvalidError(err.Error())
		}
		st := info.Settings[i]
		if seen[st.StorageKey()] {
			return adminapi.InvalidError(fmt.Sprintf("setting %q was provided more than once", st.Key))
		}
		seen[st.StorageKey()] = true
		writes = append(writes, write{st.StorageKey(), v})
	}

	data := s.srv.pluginData
	for _, w := range writes {
		var err error
		if w.value == "" {
			err = data.delete(ctx, name, plugin.KindSetting, username, network, w.key)
		} else {
			err = data.set(ctx, name, plugin.KindSetting, username, network, w.key, w.value)
		}
		if err != nil {
			return fmt.Errorf("storing setting %q: %w", w.key, err)
		}
	}
	return nil
}
