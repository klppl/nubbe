package bouncer

import (
	"errors"
	"fmt"
	"slices"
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
	if len(plugins) == 0 {
		ctx.print("no per-user plugins are loaded on this server")
		return nil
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
	example := ""
	for i := range p.Settings {
		st := &p.Settings[i]
		ctx.print(fmt.Sprintf("  %s (%s): %s", st.Key, st.Type, userPluginSettingText(st)))
		if example == "" {
			example = st.Key
		}
	}
	defer func() {
		if example != "" {
			ctx.print(fmt.Sprintf(`to change a setting, type: plugin %s set %s <value>   (short: %s %s <value>)`, name, example, name, example))
		}
	}()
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
		if example == "" {
			example = st.Key
		}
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
			if st.Key == key || st.StorageKey() == key {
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

// popBoolFlag removes "-name" from params, wherever it appears.
func popBoolFlag(params []string, name string) (rest []string, set bool) {
	for _, p := range params {
		if p == "-"+name || p == "--"+name {
			set = true
			continue
		}
		rest = append(rest, p)
	}
	return rest, set
}

// pluginUIScope resolves the -network and -server flags of "plugin ui/run"
// into the admin service scope: username "" is the server scope.
func pluginUIScope(ctx *serviceContext, params []string) (rest []string, username string, net *network, err error) {
	params, netName, netSet, err := popNetworkFlag(params)
	if err != nil {
		return nil, "", nil, err
	}
	params, server := popBoolFlag(params, "server")
	if server {
		if !ctx.admin {
			return nil, "", nil, fmt.Errorf("-server requires bouncer administrator privileges")
		}
		if netSet {
			return nil, "", nil, fmt.Errorf("-server and -network cannot be combined")
		}
		return params, "", nil, nil
	}
	if ctx.user == nil {
		return nil, "", nil, fmt.Errorf("no user: use -server")
	}
	net, err = pluginNetwork(ctx, netName, netSet)
	if err != nil {
		return nil, "", nil, err
	}
	return params, ctx.user.Username, net, nil
}

func pluginUIScopeText(username string, net *network) string {
	if username == "" {
		return "the server"
	}
	return scopeText(net)
}

func handleServicePluginUI(ctx *serviceContext, params []string) error {
	params, username, net, err := pluginUIScope(ctx, params)
	if err != nil {
		return err
	}
	if len(params) != 1 {
		return fmt.Errorf("expected exactly one argument: the plugin name")
	}
	name := params[0]
	ui, err := ctx.adminService().GetPluginUI(ctx, username, networkIDOf(net), name)
	if err != nil {
		return pluginServiceError(err, "failed to show plugin %q", name)
	}
	if len(ui.Panels) == 0 && len(ui.Actions) == 0 {
		ctx.print(fmt.Sprintf("plugin %q has no panels or actions for %s", name, pluginUIScopeText(username, net)))
		return nil
	}
	for _, p := range ui.Panels {
		title := p.Title
		if title == "" {
			title = p.Key
		}
		ctx.print(fmt.Sprintf("== %s ==", title))
		if len(p.Rows) == 0 {
			empty := p.Empty
			if empty == "" {
				empty = "(empty)"
			}
			ctx.print("  " + empty)
			continue
		}
		ctx.print("  " + strings.Join(p.Columns, " | "))
		for _, r := range p.Rows {
			line := "  " + strings.ReplaceAll(strings.Join(r.Cells, " | "), "\n", " ")
			for _, ra := range r.Actions {
				line += " [" + formatServiceRowAction(ra) + "]"
			}
			ctx.print(line)
		}
	}
	for _, a := range ui.Actions {
		line := "action " + a.Key
		if a.Label != "" && a.Label != a.Key {
			line += " (" + a.Label + ")"
		}
		if a.Help != "" {
			line += ": " + a.Help
		}
		if a.Danger {
			line += " [danger]"
		}
		if a.Confirm != "" {
			line += " [needs -yes: " + a.Confirm + "]"
		}
		ctx.print(line)
		for _, f := range a.Fields {
			detail := f.Type
			if len(f.Options) > 0 {
				detail += ": " + strings.Join(f.Options, "|")
			}
			if f.Default != "" && f.Type != string(plugin.SettingSecret) {
				detail += ", default " + f.Default
			}
			fl := fmt.Sprintf("  %s=<%s>", f.Key, detail)
			if f.Label != "" && f.Label != f.Key {
				fl += " " + f.Label
			}
			if f.Help != "" {
				fl += ": " + f.Help
			}
			ctx.print(fl)
		}
	}
	return nil
}

// formatServiceRowAction formats a row action as "plugin run" arguments.
func formatServiceRowAction(ra adminapi.PluginRowAction) string {
	parts := []string{ra.Action}
	keys := make([]string, 0, len(ra.Values))
	for k := range ra.Values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		parts = append(parts, k+"="+ra.Values[k])
	}
	return strings.Join(parts, " ")
}

func handleServicePluginRun(ctx *serviceContext, params []string) error {
	params, username, net, err := pluginUIScope(ctx, params)
	if err != nil {
		return err
	}
	params, yes := popBoolFlag(params, "yes")
	if len(params) < 2 {
		return fmt.Errorf("expected at least two arguments: the plugin name and the action")
	}
	name, key := params[0], params[1]
	values := make(map[string]string)
	for _, arg := range params[2:] {
		k, v, ok := strings.Cut(arg, "=")
		if !ok || k == "" {
			return fmt.Errorf("invalid field %q: expected key=value", arg)
		}
		// Repeating a key builds a list value.
		if prev := values[k]; prev != "" && v != "" {
			v = prev + "\n" + v
		}
		values[k] = v
	}
	svc := ctx.adminService()
	if !yes {
		ui, err := svc.GetPluginUI(ctx, username, networkIDOf(net), name)
		if err != nil {
			return pluginServiceError(err, "failed to run %s %s", name, key)
		}
		for _, a := range ui.Actions {
			if a.MatchesKey(key) && a.Confirm != "" {
				return fmt.Errorf("%s (add -yes to run %s %s)", a.Confirm, name, key)
			}
		}
	}
	msg, err := svc.RunPluginAction(ctx, username, networkIDOf(net), name, key, values)
	if err != nil {
		return pluginServiceError(err, "failed to run %s %s", name, key)
	}
	if msg == "" {
		msg = fmt.Sprintf("ran %s %s on %s", name, key, pluginUIScopeText(username, net))
	}
	ctx.print(msg)
	return nil
}
