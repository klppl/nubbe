package bouncer

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/plugin"
)

// Friendlier BouncerServ: short aliases (*nubbe, *status), grouped help,
// "did you mean" suggestions, plugin-first commands ("plugin fish on") and
// server administration from IRC ("server plugin load", "server set").

// serviceAliasesCM are extra nicks that reach BouncerServ, casemapped. Nicks
// can't start with "*" on IRC, so they never clash with real users.
var serviceAliasesCM = []string{"*nubbe", "*status"}

// isServiceNickCM reports whether a casemapped nick addresses BouncerServ.
func isServiceNickCM(nickCM string) bool {
	return nickCM == serviceNickCM || slices.Contains(serviceAliasesCM, nickCM)
}

// serviceTopics describes the top-level commands in "help".
var serviceTopics = []struct {
	name, desc string
	admin      bool
}{
	{"network", "add, change and remove your IRC networks", false},
	{"channel", "saved channels of the current network", false},
	{"plugin", `plugins: "plugin" lists them, "plugin <name>" shows one`, false},
	{"sasl", "SASL login to a network", false},
	{"certfp", "client certificate (SASL EXTERNAL) for a network", false},
	{"device-certificate", "certificates that log you in to Nubbe", false},
	{"user", "accounts", false},
	{"server", "server status, settings and plugins", true},
}

func handleServiceHelp(ctx *serviceContext, params []string) error {
	if len(params) == 0 {
		printServiceOverview(ctx)
		return nil
	}
	if len(params) >= 1 && (params[0] == "plugin" || params[0] == "plugins") && len(params) == 2 && ctx.pluginExists(params[1]) {
		if ctx.pluginServerOnly(params[1]) {
			if ctx.printPluginCommandsHelp(params[1]) {
				return nil
			}
			return ctx.withSuggestion(fmt.Errorf("unknown command %q", params[1]), params)
		}
		return handleServicePluginFirst(ctx, params[1], nil)
	}
	cmd, rest, err := serviceCommands.Get(params)
	if err != nil {
		if ctx.srv != nil && ctx.srv.pluginManager() != nil && ctx.srv.handlePluginServiceHelp(ctx, params) {
			return nil
		}
		if len(params) == 1 && ctx.pluginExists(params[0]) {
			if ctx.printPluginCommandsHelp(params[0]) {
				return nil
			}
			if !ctx.pluginServerOnly(params[0]) && ctx.user != nil {
				return handleServicePluginFirst(ctx, params[0], nil)
			}
		}
		return ctx.withSuggestion(err, params)
	}
	words := params[:len(params)-len(rest)]
	if len(cmd.children) > 0 {
		if len(words) == 1 && words[0] == "plugin" {
			ctx.print(`Short forms: "plugin" lists plugins, "plugin <name>" (or just "<name>") shows one, "plugin <name> on|off|default", "plugin <name> set|reset <key> [value]", "plugin <name> run <action> key=value...". Per-network settings and actions use the network you're connected to.`)
		}
		printServiceCommandList(ctx, cmd.children, words)
		return nil
	}
	ctx.print("usage: " + strings.TrimSpace(strings.Join(words, " ")+" "+cmd.usage))
	if cmd.desc != "" {
		ctx.print(cmd.desc)
	}
	return nil
}

func printServiceOverview(ctx *serviceContext) {
	ctx.print(`Nubbe commands. Type "help <topic>" for details, for example "help network".`)
	width := 0
	for _, t := range serviceTopics {
		width = max(width, len(t.name))
	}
	for _, t := range serviceTopics {
		if t.admin && !ctx.admin {
			continue
		}
		cmd := serviceCommands[t.name]
		if cmd == nil || (cmd.admin && !ctx.admin) {
			continue
		}
		ctx.print(fmt.Sprintf("  %-*s  %s", width, t.name, t.desc))
	}
	if ctx.srv != nil && ctx.srv.pluginManager() != nil {
		var names []string
		ctx.srv.appendPluginCommandHelp(ctx.admin, &names)
		if len(names) > 0 {
			ctx.print("Plugin commands: " + strings.Join(names, ", "))
		}
	}
	ctx.print(`Commands can be shortened ("net st" = "network status"). You can also write to *nubbe instead of BouncerServ.`)
}

// printServiceCommandList prints the leaf commands under cmds, one per line.
func printServiceCommandList(ctx *serviceContext, cmds serviceCommandSet, prefix []string) {
	type entry struct{ name, desc string }
	var entries []entry
	var walk func(cmds serviceCommandSet, prefix []string)
	walk = func(cmds serviceCommandSet, prefix []string) {
		for _, name := range cmds.Names() {
			cmd := cmds[name]
			if cmd.admin && !ctx.admin {
				continue
			}
			if !cmd.global && ctx.user == nil {
				continue
			}
			words := append(slices.Clone(prefix), name)
			if len(cmd.children) > 0 {
				walk(cmd.children, words)
				continue
			}
			entries = append(entries, entry{strings.Join(words, " "), cmd.desc})
		}
	}
	walk(cmds, prefix)
	width := 0
	for _, e := range entries {
		width = max(width, len(e.name))
	}
	for _, e := range entries {
		ctx.print(fmt.Sprintf("  %-*s  %s", width, e.name, e.desc))
	}
	ctx.print(fmt.Sprintf(`Type "help %s <command>" for its options.`, strings.Join(prefix, " ")))
}

// pluginExists reports whether name is a plugin loaded on this server.
func (ctx *serviceContext) pluginExists(name string) bool {
	if ctx.srv == nil {
		return false
	}
	m := ctx.srv.pluginManager()
	return m != nil && slices.Contains(m.Plugins(), name)
}

func (ctx *serviceContext) pluginServerOnly(name string) bool {
	if ctx.srv == nil {
		return false
	}
	meta, ok := ctx.srv.pluginManager().ServerMetadata(name)
	return ok && meta.ServerOnly
}

// withSuggestion adds a "did you mean" hint to a command lookup error.
func (ctx *serviceContext) withSuggestion(err error, words []string) error {
	if len(words) == 0 || strings.Contains(err.Error(), "ambiguous") {
		return fmt.Errorf(`%v (type "help" for a list of commands)`, err)
	}
	// Find the level at which the lookup failed.
	cmds := serviceCommands
	i := 0
	for ; i < len(words)-1; i++ {
		cmd := lookupServiceCommand(cmds, words[i])
		if cmd == nil || len(cmd.children) == 0 {
			break
		}
		cmds = cmd.children
	}
	var candidates []string
	for name, cmd := range cmds {
		if cmd.admin && !ctx.admin {
			continue
		}
		candidates = append(candidates, name)
	}
	if i == 0 && ctx.srv != nil && ctx.srv.pluginManager() != nil {
		for _, info := range ctx.srv.pluginManager().PluginInfos() {
			if info.ServerOnly && !ctx.admin {
				continue
			}
			candidates = append(candidates, info.Name)
		}
		var pluginCmds []string
		ctx.srv.appendPluginCommandHelp(ctx.admin, &pluginCmds)
		for _, c := range pluginCmds {
			candidates = append(candidates, strings.Fields(c)[0])
		}
	}
	if s := closestWord(words[i], candidates); s != "" {
		guess := append(slices.Clone(words[:i]), s)
		return fmt.Errorf(`%v: did you mean "%s"? (type "help" for a list of commands)`, err, strings.Join(guess, " "))
	}
	return fmt.Errorf(`%v (type "help" for a list of commands)`, err)
}

// lookupServiceCommand resolves a possibly abbreviated command name.
func lookupServiceCommand(cmds serviceCommandSet, name string) *serviceCommand {
	if cmd, ok := cmds[name]; ok {
		return cmd
	}
	var found *serviceCommand
	for k, cmd := range cmds {
		if strings.HasPrefix(k, name) {
			if found != nil {
				return nil
			}
			found = cmd
		}
	}
	return found
}

// closestWord returns the candidate nearest to word, if it's close enough to
// be a typo.
func closestWord(word string, candidates []string) string {
	word = strings.ToLower(word)
	best, bestDist := "", 3
	sort.Strings(candidates)
	for _, c := range candidates {
		if d := editDistance(word, strings.ToLower(c)); d < bestDist {
			best, bestDist = c, d
		}
	}
	if best != "" && bestDist >= len(word) {
		return ""
	}
	return best
}

func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

// rewriteServiceWords turns the short forms into regular commands. handled
// is set when the command was run directly.
func rewriteServiceWords(ctx *serviceContext, words []string) (rewritten []string, handled bool, err error) {
	if len(words) == 0 {
		return words, false, nil
	}
	first := strings.ToLower(words[0])
	if first == "plugins" {
		words = append([]string{"plugin"}, words[1:]...)
		first = "plugin"
	}
	if first != "plugin" {
		return words, false, nil
	}
	if len(words) == 1 {
		return nil, true, handleServicePluginOverview(ctx)
	}
	// "plugin <name> ..." where name is a loaded plugin and not a subcommand.
	if _, isSub := serviceCommands["plugin"].children[words[1]]; !isSub && ctx.pluginExists(words[1]) {
		if ctx.user == nil {
			return nil, true, fmt.Errorf("this command must be run as a user (try running with user run)")
		}
		return nil, true, handleServicePluginFirst(ctx, words[1], words[2:])
	}
	return words, false, nil
}

func handleServicePluginOverview(ctx *serviceContext) error {
	if ctx.user == nil {
		return fmt.Errorf("this command must be run as a user (try running with user run)")
	}
	if err := handleServicePluginList(ctx, nil); err != nil {
		return err
	}
	ctx.print(`"plugin <name>" shows a plugin, "plugin <name> on|off" turns it on or off, "plugin <name> set <key> <value>" changes a setting.`)
	return nil
}

// pluginVerbs maps the words after "plugin <name>" to plugin subcommands.
var pluginVerbs = map[string]string{
	"on": "enable", "enable": "enable",
	"off": "disable", "disable": "disable",
	"default": "inherit", "inherit": "inherit",
	"set": "set", "reset": "reset", "unset": "reset",
	"show": "show", "info": "show", "status": "show",
	"ui": "ui", "data": "ui",
	"run": "run", "do": "run",
}

// handleServicePluginFirst runs "plugin <name> [verb args...]".
func handleServicePluginFirst(ctx *serviceContext, name string, args []string) error {
	if len(args) == 0 {
		return handleServicePluginDescribe(ctx, name)
	}
	verb, ok := pluginVerbs[strings.ToLower(args[0])]
	rest := args[1:]
	if !ok {
		// The plugin's own BouncerServ commands: "plugin fish setkey ..." is
		// "fish setkey ...", "plugin watch seen bob" is "seen bob".
		if handled, err := ctx.runOwnPluginCommand(name, args); handled {
			return err
		}
		if strings.EqualFold(args[0], "help") {
			return handleServiceHelp(ctx, []string{name})
		}
		// "qauth username alx" sets a setting, like "plugin qauth set
		// username alx".
		if _, err := pluginSettingDecl(ctx.srv, name, args[0]); err == nil {
			if len(rest) == 0 {
				return fmt.Errorf(`give a value: "plugin %s set %s <value>" (or "plugin %s reset %s" for the default)`, name, args[0], name, args[0])
			}
			return handleServicePluginSet(ctx, append([]string{name, args[0]}, rest...))
		}
		return ctx.unknownPluginWord(name, args[0])
	}
	switch verb {
	case "enable":
		return handleServicePluginEnable(ctx, append([]string{name}, rest...))
	case "disable":
		return handleServicePluginDisable(ctx, append([]string{name}, rest...))
	case "inherit":
		return handleServicePluginInherit(ctx, append([]string{name}, rest...))
	case "set":
		return handleServicePluginSet(ctx, append([]string{name}, rest...))
	case "reset":
		return handleServicePluginReset(ctx, append([]string{name}, rest...))
	case "show":
		return handleServicePluginDescribe(ctx, name)
	case "ui":
		return handleServicePluginUI(ctx, ctx.withCurrentNetwork(append([]string{name}, rest...)))
	case "run":
		if len(rest) == 0 {
			return fmt.Errorf(`usage: plugin %s run <action> [key=value...] (type "plugin %s" to list actions)`, name, name)
		}
		return ctx.runPluginActionHere(name, rest)
	}
	return nil
}

// unknownPluginWord explains what can follow a plugin's name.
func (ctx *serviceContext) unknownPluginWord(name, word string) error {
	var parts []string
	for _, info := range ctx.srv.pluginManager().PluginInfos() {
		if info.Name != name {
			continue
		}
		var keys []string
		for _, st := range info.Settings {
			keys = append(keys, st.Key)
		}
		if len(keys) > 0 {
			parts = append(parts, "settings: "+strings.Join(keys, ", "))
		}
	}
	if cmds := ctx.pluginCommands(name); len(cmds) > 0 {
		parts = append(parts, "commands: "+strings.Join(cmds, ", "))
	}
	parts = append(parts, "or on, off, help")
	return fmt.Errorf(`%s has no setting or command %q. %s (type "%s" to see everything)`, name, word, strings.Join(parts, "; "), name)
}

// isPluginShortcut reports whether "<plugin> <word> ..." should be read as
// "plugin <plugin> <word> ...": a verb (on, off, set...), "help" or one of
// the plugin's settings.
func (ctx *serviceContext) isPluginShortcut(name, word string) bool {
	if _, ok := pluginVerbs[strings.ToLower(word)]; ok {
		return true
	}
	if strings.EqualFold(word, "help") {
		return true
	}
	_, err := pluginSettingDecl(ctx.srv, name, word)
	return err == nil
}

// withCurrentNetwork adds "-network <current>" when the client is bound to a
// network and no scope flag was given.
func (ctx *serviceContext) withCurrentNetwork(params []string) []string {
	if ctx.network == nil {
		return params
	}
	for _, p := range params {
		if p == "-server" || p == "--server" || strings.HasPrefix(strings.TrimLeft(p, "-"), "network") && strings.HasPrefix(p, "-") {
			return params
		}
	}
	return append(params, "-network", ctx.network.GetName())
}

// runPluginActionHere runs an action on the current network, falling back to
// the user-wide scope for actions that aren't per network.
func (ctx *serviceContext) runPluginActionHere(name string, args []string) error {
	params := append([]string{name}, args...)
	scoped := ctx.withCurrentNetwork(params)
	if len(scoped) == len(params) {
		return handleServicePluginRun(ctx, params)
	}
	if ctx.pluginHasAction(name, args[0], ctx.network) {
		return handleServicePluginRun(ctx, scoped)
	}
	return handleServicePluginRun(ctx, params)
}

func (ctx *serviceContext) pluginHasAction(name, action string, net *network) bool {
	ui, err := ctx.adminService().GetPluginUI(ctx, ctx.user.Username, networkIDOf(net), name)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(ui.Actions, func(a adminapi.PluginAction) bool { return a.Key == action })
}

// runOwnPluginCommand runs one of the plugin's BouncerServ commands.
func (ctx *serviceContext) runOwnPluginCommand(name string, args []string) (bool, error) {
	own := ctx.pluginCommands(name)
	for _, words := range [][]string{append([]string{name}, args...), args} {
		cmd, _, ok := ctx.srv.matchPluginCommand(words)
		if ok && slices.Contains(own, cmd.Name) {
			return ctx.srv.handlePluginServiceCommand(ctx, words)
		}
	}
	return false, nil
}

// pluginCommandDefs lists the BouncerServ commands a plugin provides that the
// caller is allowed to see.
func (ctx *serviceContext) pluginCommandDefs(name string) []plugin.Command {
	if ctx.srv == nil {
		return nil
	}
	var out []plugin.Command
	for _, cmd := range ctx.srv.pluginManager().PluginCommands(name) {
		if cmd.Admin && !ctx.admin {
			continue
		}
		out = append(out, cmd)
	}
	return out
}

// pluginCommands lists the BouncerServ command names a plugin provides that the
// caller is allowed to see.
func (ctx *serviceContext) pluginCommands(name string) []string {
	defs := ctx.pluginCommandDefs(name)
	if len(defs) == 0 {
		return nil
	}
	names := make([]string, len(defs))
	for i, cmd := range defs {
		names[i] = cmd.Name
	}
	return names
}

func (ctx *serviceContext) printPluginCommandsHelp(name string) bool {
	defs := ctx.pluginCommandDefs(name)
	if len(defs) == 0 {
		return false
	}
	ctx.print(name + " commands:")
	for _, cmd := range defs {
		line := "  " + cmd.Name
		if cmd.Usage != "" {
			line += " " + cmd.Usage
		}
		if cmd.Desc != "" {
			line += ": " + cmd.Desc
		}
		ctx.print(line)
	}
	return true
}

// handleServicePluginDescribe shows everything about one plugin: state,
// settings, data, actions and commands, for all networks and the current one.
func handleServicePluginDescribe(ctx *serviceContext, name string) error {
	if err := handleServicePluginShow(ctx, []string{name}); err != nil {
		return err
	}
	svc := ctx.adminService()
	var actions []string
	for _, net := range []*network{nil, ctx.network} {
		if net == nil && len(actions) > 0 {
			continue
		}
		ui, err := svc.GetPluginUI(ctx, ctx.user.Username, networkIDOf(net), name)
		if err != nil || (len(ui.Panels) == 0 && len(ui.Actions) == 0) {
			continue
		}
		params := []string{name}
		if net != nil {
			params = append(params, "-network", net.GetName())
		}
		if err := handleServicePluginUI(ctx, params); err != nil {
			return err
		}
		for _, a := range ui.Actions {
			if !slices.Contains(actions, a.Key) {
				actions = append(actions, a.Key)
			}
		}
	}
	if cmds := ctx.pluginCommands(name); len(cmds) > 0 {
		ctx.print("commands: " + strings.Join(cmds, ", ") + fmt.Sprintf(` (type "help %s" for usage)`, cmds[0]))
	}
	hint := fmt.Sprintf("turn it on or off: plugin %s on|off", name)
	if len(actions) > 0 {
		hint += fmt.Sprintf(". Run an action: plugin %s run <action> key=value...", name)
	}
	ctx.print(hint)
	if ctx.network != nil {
		ctx.print("per-network settings and actions apply to " + ctx.network.GetName() + "; add -network <name> for another network")
	}
	return nil
}

// Server administration: "server plugin ..." and "server settings|set|reset".

func handleServiceServerPluginList(ctx *serviceContext, params []string) error {
	if len(params) > 0 {
		return fmt.Errorf("unexpected argument: %v", params[0])
	}
	plugins, err := ctx.adminService().ListServerPlugins(ctx)
	if err != nil {
		return serviceError(err, "failed to list server plugins")
	}
	for _, loaded := range []bool{true, false} {
		if loaded {
			ctx.print("loaded:")
		} else {
			ctx.print("available:")
		}
		n := 0
		for _, p := range plugins {
			if p.Loaded != loaded {
				continue
			}
			n++
			line := "  " + p.Name
			var tags []string
			if p.Source == adminapi.PluginSourceConfig {
				tags = append(tags, "config file")
			}
			if p.Disabled {
				tags = append(tags, "crashed, disabled")
			}
			if len(tags) > 0 {
				line += " [" + strings.Join(tags, ", ") + "]"
			}
			if p.Description != "" {
				line += ": " + p.Description
			}
			ctx.print(line)
		}
		if n == 0 {
			ctx.print("  (none)")
		}
	}
	ctx.print(`"server plugin load <name>" loads one; "server plugin show <name>" shows its options.`)
	return nil
}

func findServerPlugin(ctx *serviceContext, name string) (*adminapi.ServerPlugin, error) {
	plugins, err := ctx.adminService().ListServerPlugins(ctx)
	if err != nil {
		return nil, serviceError(err, "failed to list server plugins")
	}
	for i := range plugins {
		if plugins[i].Name == name {
			return &plugins[i], nil
		}
	}
	var names []string
	for _, p := range plugins {
		names = append(names, p.Name)
	}
	if s := closestWord(name, names); s != "" {
		return nil, fmt.Errorf("unknown plugin %q: did you mean %q?", name, s)
	}
	return nil, fmt.Errorf("unknown plugin %q", name)
}

func handleServiceServerPluginShow(ctx *serviceContext, params []string) error {
	if len(params) != 1 {
		return fmt.Errorf("expected exactly one argument: the plugin name")
	}
	p, err := findServerPlugin(ctx, params[0])
	if err != nil {
		return err
	}
	state := "available"
	if p.Loaded {
		state = "loaded"
	}
	if p.Source == adminapi.PluginSourceConfig {
		state += ", from the config file"
	}
	line := fmt.Sprintf("%s [%s]", p.Name, state)
	if p.Description != "" {
		line += ": " + p.Description
	}
	ctx.print(line)
	for _, st := range p.Settings {
		value := "(default: " + st.Default + ")"
		if st.Default == "" {
			value = "(not set)"
		}
		if st.Type == plugin.SettingSecret {
			if p.HasSecret[st.Key] {
				value = "(set)"
			}
		} else if v := p.Values[st.Key]; len(v) > 0 {
			value = strings.Join(v, ", ")
		}
		l := fmt.Sprintf("  %s (%s): %s", st.Key, st.Type, value)
		if st.Help != "" {
			l += " — " + st.Help
		}
		ctx.print(l)
	}
	if p.Configurable && !p.Typed {
		ctx.print("  takes free-form options: server plugin set " + p.Name + " <key> <value...>")
	}
	if len(p.Commands) > 0 {
		ctx.print("  commands: " + strings.Join(p.Commands, ", "))
	}
	return nil
}

// parseKeyValues parses key=value arguments; repeating a key builds a list.
func parseKeyValues(args []string) (map[string][]string, error) {
	cfg := make(map[string][]string)
	for _, arg := range args {
		k, v, ok := strings.Cut(arg, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("invalid option %q: expected key=value", arg)
		}
		cfg[k] = append(cfg[k], v)
	}
	return cfg, nil
}

func handleServiceServerPluginLoad(ctx *serviceContext, params []string) error {
	if len(params) < 1 {
		return fmt.Errorf("usage: server plugin load <name> [key=value...]")
	}
	name := params[0]
	if _, err := findServerPlugin(ctx, name); err != nil {
		return err
	}
	cfg, err := parseKeyValues(params[1:])
	if err != nil {
		return err
	}
	if err := ctx.adminService().LoadServerPlugin(ctx, name, cfg); err != nil {
		return serverPluginError(err, name, "load")
	}
	ctx.print(fmt.Sprintf(`loaded plugin %s. Users can now turn it on and configure it with "plugin %s".`, name, name))
	return nil
}

func handleServiceServerPluginUnload(ctx *serviceContext, params []string) error {
	if len(params) != 1 {
		return fmt.Errorf("usage: server plugin unload <name>")
	}
	name := params[0]
	if _, err := findServerPlugin(ctx, name); err != nil {
		return err
	}
	if err := ctx.adminService().UnloadServerPlugin(ctx, name); err != nil {
		return serverPluginError(err, name, "unload")
	}
	ctx.print(fmt.Sprintf("unloaded plugin %s. Users' settings are kept for when it's loaded again.", name))
	return nil
}

func handleServiceServerPluginSet(ctx *serviceContext, params []string) error {
	if len(params) < 3 {
		return fmt.Errorf("usage: server plugin set <name> <key> <value...> (each value is one item of a list option)")
	}
	return changeServerPluginOption(ctx, params[0], params[1], params[2:])
}

func handleServiceServerPluginReset(ctx *serviceContext, params []string) error {
	if len(params) != 2 {
		return fmt.Errorf("usage: server plugin reset <name> <key>")
	}
	return changeServerPluginOption(ctx, params[0], params[1], nil)
}

// changeServerPluginOption changes one option of an admin-managed plugin and
// keeps the others. values nil resets the option.
func changeServerPluginOption(ctx *serviceContext, name, key string, values []string) error {
	p, err := findServerPlugin(ctx, name)
	if err != nil {
		return err
	}
	if !p.Loaded {
		return fmt.Errorf(`plugin %s isn't loaded: use "server plugin load %s %s=..."`, name, name, key)
	}
	isSecret := false
	if p.Typed {
		i := slices.IndexFunc(p.Settings, func(st plugin.Setting) bool { return st.Key == key })
		if i < 0 {
			var keys []string
			for _, st := range p.Settings {
				keys = append(keys, st.Key)
			}
			if len(keys) == 0 {
				return fmt.Errorf("plugin %s has no options", name)
			}
			return fmt.Errorf("plugin %s has no option %q (options: %s)", name, key, strings.Join(keys, ", "))
		}
		isSecret = p.Settings[i].Type == plugin.SettingSecret
	}
	cfg := make(map[string][]string, len(p.Values)+1)
	for k, v := range p.Values {
		cfg[k] = slices.Clone(v)
	}
	switch {
	case values != nil:
		cfg[key] = values
	case isSecret:
		cfg[key] = []string{""}
	default:
		delete(cfg, key)
	}
	if err := ctx.adminService().UpdateServerPluginConfig(ctx, name, cfg); err != nil {
		return serverPluginError(err, name, "configure")
	}
	if values == nil {
		ctx.print(fmt.Sprintf("reset %s %s to its default", name, key))
	} else {
		ctx.print(fmt.Sprintf("updated %s %s", name, key))
	}
	return nil
}

func serverPluginError(err error, name, op string) error {
	switch {
	case errors.Is(err, adminapi.ErrForbidden):
		return fmt.Errorf("plugin %s is set in the config file: change its plugin block there and reload Nubbe (SIGHUP)", name)
	case errors.Is(err, adminapi.ErrNotFound) && op != "load":
		return fmt.Errorf(`plugin %s isn't loaded (type "server plugin list")`, name)
	}
	return serviceError(err, "failed to %s plugin %s", op, name)
}

func handleServiceServerSettings(ctx *serviceContext, params []string) error {
	if len(params) > 0 {
		return fmt.Errorf("unexpected argument: %v", params[0])
	}
	settings, err := ctx.adminService().GetServerSettings(ctx)
	if err != nil {
		return serviceError(err, "failed to read server settings")
	}
	for _, st := range settings {
		source := "config file"
		if st.Source == "override" {
			source = "set here"
		}
		value := strings.ReplaceAll(st.Value, "\n", " / ")
		if value == "" {
			value = "(empty)"
		}
		ctx.print(fmt.Sprintf("  %s: %s [%s]", st.Key, value, source))
	}
	ctx.print(`"server set <key> <value>" changes one, "server reset <key>" goes back to the config file value.`)
	return nil
}

func handleServiceServerSet(ctx *serviceContext, params []string) error {
	if len(params) < 2 {
		return fmt.Errorf("usage: server set <%s> <value...>", strings.Join(adminapi.ServerSettingKeys(), "|"))
	}
	key, value := params[0], strings.Join(params[1:], " ")
	if !slices.Contains(adminapi.ServerSettingKeys(), key) {
		return fmt.Errorf("unknown setting %q (settings: %s)", key, strings.Join(adminapi.ServerSettingKeys(), ", "))
	}
	if err := ctx.adminService().UpdateServerSetting(ctx, key, value); err != nil {
		return serviceError(err, "failed to change %s", key)
	}
	ctx.print(fmt.Sprintf("updated %s", key))
	return nil
}

func handleServiceServerReset(ctx *serviceContext, params []string) error {
	if len(params) != 1 {
		return fmt.Errorf("usage: server reset <%s>", strings.Join(adminapi.ServerSettingKeys(), "|"))
	}
	if err := ctx.adminService().ResetServerSetting(ctx, params[0]); err != nil {
		if errors.Is(err, adminapi.ErrNotFound) {
			return fmt.Errorf("unknown setting %q (settings: %s)", params[0], strings.Join(adminapi.ServerSettingKeys(), ", "))
		}
		return serviceError(err, "failed to reset %s", params[0])
	}
	ctx.print(fmt.Sprintf("%s is back to the config file value", params[0]))
	return nil
}
