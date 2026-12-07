package nubbe

import (
	"errors"
	"fmt"
	"strings"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/plugin"
)

// BouncerServ "plugin ..." commands: per-user plugin enablement and settings,
// through the admin service like the web UI and the JSON API.

// pluginServiceError formats an admin service error for BouncerServ.
func pluginServiceError(err error, format string, args ...any) error {
	if errors.Is(err, adminapi.ErrNotFound) {
		return err
	}
	return serviceError(err, format, args...)
}

// popNetworkFlag removes "-network name" (or "-network=name") from params,
// wherever it appears.
func popNetworkFlag(params []string) (rest []string, network string, set bool, err error) {
	for i := 0; i < len(params); i++ {
		p := params[i]
		name, value, hasValue := strings.Cut(strings.TrimPrefix(p, "-"), "=")
		if !strings.HasPrefix(p, "-") || strings.TrimPrefix(name, "-") != "network" {
			rest = append(rest, p)
			continue
		}
		if set {
			return nil, "", false, fmt.Errorf("-network given twice")
		}
		set = true
		if hasValue {
			network = value
			continue
		}
		if i+1 >= len(params) {
			return nil, "", false, fmt.Errorf("flag needs an argument: -network")
		}
		i++
		network = params[i]
	}
	return rest, network, set, nil
}

// pluginNetwork resolves the -network flag; it returns nil when it's not
// set.
func pluginNetwork(ctx *serviceContext, name string, set bool) (*network, error) {
	if !set {
		return nil, nil
	}
	net := ctx.user.getNetwork(name)
	if net == nil {
		return nil, fmt.Errorf("unknown network %q", name)
	}
	return net, nil
}

func networkIDOf(net *network) int64 {
	if net == nil {
		return 0
	}
	return net.ID
}

func scopeText(net *network) string {
	if net == nil {
		return "all your networks"
	}
	return "network " + net.GetName()
}

func findUserPlugin(plugins []adminapi.UserPlugin, name string) *adminapi.UserPlugin {
	for i := range plugins {
		if plugins[i].Name == name {
			return &plugins[i]
		}
	}
	return nil
}

func userPluginStateText(p *adminapi.UserPlugin) string {
	state := "disabled"
	if p.Enabled {
		state = "enabled"
	}
	switch {
	case p.EnabledOverride != nil:
		state += ", set here"
	case p.OptIn:
		state += ", opt-in"
	}
	return state
}

func userPluginSettingText(st *adminapi.UserPluginSetting) string {
	switch {
	case st.Type == string(plugin.SettingSecret):
		if st.IsSet {
			return "(set)"
		}
		return "(not set)"
	case st.IsSet:
		return strings.ReplaceAll(st.Value, "\n", ", ")
	case st.Default != "":
		return "(default: " + strings.ReplaceAll(st.Default, "\n", ", ") + ")"
	default:
		return "(not set)"
	}
}

func handleServicePluginList(ctx *serviceContext, params []string) error {
	params, netName, netSet, err := popNetworkFlag(params)
	if err != nil {
		return err
	}
	if len(params) > 0 {
		return fmt.Errorf("unexpected argument: %v", params[0])
	}
	net, err := pluginNetwork(ctx, netName, netSet)
	if err != nil {
		return err
	}
	plugins, err := ctx.adminService().ListUserPlugins(ctx, ctx.user.Username, networkIDOf(net))
	if err != nil {
		return pluginServiceError(err, "failed to list plugins")
	}
	ctx.print(fmt.Sprintf("plugins for %s:", scopeText(net)))
	for i := range plugins {
		p := &plugins[i]
		line := fmt.Sprintf("%s [%s]", p.Name, userPluginStateText(p))
		if p.Description != "" {
			line += ": " + p.Description
		}
		ctx.print(line)
	}
	return nil
}

func handleServicePluginShow(ctx *serviceContext, params []string) error {
	params, netName, netSet, err := popNetworkFlag(params)
	if err != nil {
		return err
	}
	if len(params) != 1 {
		return fmt.Errorf("expected exactly one argument: the plugin name")
	}
	name := params[0]
	net, err := pluginNetwork(ctx, netName, netSet)
	if err != nil {
		return err
	}
	if net == nil {
		net = ctx.network
	}
	svc := ctx.adminService()
	plugins, err := svc.ListUserPlugins(ctx, ctx.user.Username, 0)
	if err != nil {
		return pluginServiceError(err, "failed to show plugin")
	}
	p := findUserPlugin(plugins, name)
	if p == nil {
		return fmt.Errorf("unknown plugin %q", name)
	}
	line := fmt.Sprintf("%s [%s on all networks]", p.Name, userPluginStateText(p))
	if p.Description != "" {
		line += ": " + p.Description
	}
	ctx.print(line)
	for i := range p.Settings {
		st := &p.Settings[i]
		ctx.print(fmt.Sprintf("  %s (%s): %s", st.Key, st.Type, userPluginSettingText(st)))
	}
	if net == nil {
		return nil
	}
	netPlugins, err := svc.ListUserPlugins(ctx, ctx.user.Username, net.ID)
	if err != nil {
		return pluginServiceError(err, "failed to show plugin")
	}
	np := findUserPlugin(netPlugins, name)
	if np == nil {
		return nil
	}
	ctx.print(fmt.Sprintf("on network %s: %s", net.GetName(), userPluginStateText(np)))
	for i := range np.Settings {
		st := &np.Settings[i]
		ctx.print(fmt.Sprintf("  %s (%s, per network): %s", st.Key, st.Type, userPluginSettingText(st)))
	}
	return nil
}

func handleServicePluginEnabled(ctx *serviceContext, params []string, enabled *bool) error {
	params, netName, netSet, err := popNetworkFlag(params)
	if err != nil {
		return err
	}
	if len(params) != 1 {
		return fmt.Errorf("expected exactly one argument: the plugin name")
	}
	net, err := pluginNetwork(ctx, netName, netSet)
	if err != nil {
		return err
	}
	name := params[0]
	if err := ctx.adminService().SetUserPluginEnabled(ctx, ctx.user.Username, networkIDOf(net), name, enabled); err != nil {
		return pluginServiceError(err, "failed to update plugin %q", name)
	}
	switch {
	case enabled == nil:
		ctx.print(fmt.Sprintf("plugin %q now inherits its state on %s", name, scopeText(net)))
	case *enabled:
		ctx.print(fmt.Sprintf("enabled plugin %q on %s", name, scopeText(net)))
	default:
		ctx.print(fmt.Sprintf("disabled plugin %q on %s", name, scopeText(net)))
	}
	return nil
}

func handleServicePluginEnable(ctx *serviceContext, params []string) error {
	enabled := true
	return handleServicePluginEnabled(ctx, params, &enabled)
}

func handleServicePluginDisable(ctx *serviceContext, params []string) error {
	enabled := false
	return handleServicePluginEnabled(ctx, params, &enabled)
}

func handleServicePluginInherit(ctx *serviceContext, params []string) error {
	return handleServicePluginEnabled(ctx, params, nil)
}

// pluginSettingDecl returns the declaration of a plugin setting.
func pluginSettingDecl(srv *Server, name, key string) (plugin.Setting, error) {
	infos := srv.pluginManager().PluginInfos()
	if len(infos) == 0 {
		return plugin.Setting{}, errNoPlugins
	}
	for _, info := range infos {
		if info.Name != name {
			continue
		}
		for _, st := range info.Settings {
			if st.Key == key {
				return st, nil
			}
		}
		return plugin.Setting{}, fmt.Errorf("plugin %q has no setting %q", name, key)
	}
	return plugin.Setting{}, fmt.Errorf("unknown plugin %q", name)
}

func setServicePluginSetting(ctx *serviceContext, params []string, reset bool) error {
	params, netName, netSet, err := popNetworkFlag(params)
	if err != nil {
		return err
	}
	if reset && len(params) != 2 {
		return fmt.Errorf("expected exactly two arguments: the plugin name and the setting")
	} else if !reset && len(params) < 3 {
		return fmt.Errorf("expected at least three arguments: the plugin name, the setting and its value")
	}
	name, key := params[0], params[1]
	st, err := pluginSettingDecl(ctx.srv, name, key)
	if err != nil {
		return err
	}
	net, err := pluginNetwork(ctx, netName, netSet)
	if err != nil {
		return err
	}
	if st.Scope == plugin.ScopeNetwork && net == nil {
		if ctx.network == nil {
			return fmt.Errorf("setting %q is per network: use -network", key)
		}
		net = ctx.network
	}
	var value string
	if !reset {
		sep := " "
		if st.Type == plugin.SettingList {
			sep = "\n"
		}
		value = strings.Join(params[2:], sep)
	}
	err = ctx.adminService().SetUserPluginSettings(ctx, ctx.user.Username, networkIDOf(net), name, map[string]string{key: value})
	if err != nil {
		return pluginServiceError(err, "failed to update setting %q", key)
	}
	where := "all your networks"
	if st.Scope == plugin.ScopeNetwork {
		where = "network " + net.GetName()
	}
	if reset {
		ctx.print(fmt.Sprintf("reset %s %s on %s", name, key, where))
	} else {
		ctx.print(fmt.Sprintf("updated %s %s on %s", name, key, where))
	}
	return nil
}

func handleServicePluginSet(ctx *serviceContext, params []string) error {
	return setServicePluginSetting(ctx, params, false)
}

func handleServicePluginReset(ctx *serviceContext, params []string) error {
	return setServicePluginSetting(ctx, params, true)
}
