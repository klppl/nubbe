package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
)

const pluginUsage = "usage: nubbectl api plugin <list|enable|disable|inherit|set|ui|run> [user] [plugin] [action] [key=value...] [-network ID] [-server] [-stdin KEY]"

// runAPIPlugin implements "nubbectl api plugin ...": per-user plugin
// enablement and settings.
func runAPIPlugin(ctx context.Context, opts *apiOptions, args []string) error {
	groupFlags := newSubFlagSet("nubbectl api plugin", opts.stderr)
	opts.addCommonFlags(groupFlags)
	if err := groupFlags.Parse(args); err != nil {
		return err
	}
	rest := groupFlags.Args()
	if len(rest) == 0 {
		return errors.New(pluginUsage)
	}
	action := rest[0]
	if action == "ui" || action == "run" {
		return runAPIPluginUI(ctx, opts, action, rest[1:])
	}

	fs := newSubFlagSet("nubbectl api plugin "+action, opts.stderr)
	opts.addCommonFlags(fs)
	var networkID int64
	fs.Int64Var(&networkID, "network", 0, "network ID (default: user-wide settings)")
	var stdinKey string
	var usage string
	var minArgs, maxArgs int
	switch action {
	case "list":
		usage, minArgs, maxArgs = "<user> [-network ID]", 1, 1
	case "enable", "disable", "inherit":
		usage, minArgs, maxArgs = "<user> <plugin> [-network ID]", 2, 2
	case "set":
		fs.StringVar(&stdinKey, "stdin", "", "read the value of this setting from stdin (for secrets)")
		usage, minArgs, maxArgs = "<user> <plugin> [key=value...] [-stdin KEY] [-network ID]", 2, -1
	default:
		return fmt.Errorf("unknown plugin subcommand %q (expected list, enable, disable, inherit, set, ui or run)", action)
	}
	pos, err := parseMixedArgs(fs, rest[1:])
	if err != nil {
		return err
	}
	if len(pos) < minArgs || (maxArgs >= 0 && len(pos) > maxArgs) {
		return fmt.Errorf("usage: nubbectl api plugin %s %s", action, usage)
	}
	if networkID < 0 {
		return fmt.Errorf("invalid network ID %d", networkID)
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}

	var values map[string]string
	if action == "set" {
		values, err = parsePluginValues(pos[2:])
		if err != nil {
			return err
		}
		if stdinKey != "" {
			if _, dup := values[stdinKey]; dup {
				return fmt.Errorf("setting %q given both as an argument and with -stdin", stdinKey)
			}
			v, err := readStdinValue(opts.stdin)
			if err != nil {
				return err
			}
			values[stdinKey] = v
		}
		if len(values) == 0 {
			return fmt.Errorf("usage: nubbectl api plugin set %s", usage)
		}
	}

	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	user := pos[0]
	updated := map[string]any{"user": user}
	if networkID != 0 {
		updated["network"] = networkID
	}
	scope := "all networks"
	if networkID != 0 {
		scope = fmt.Sprintf("network %d", networkID)
	}
	switch action {
	case "list":
		plugins, err := client.ListUserPlugins(ctx, user, networkID)
		if err != nil {
			return err
		}
		if opts.output == "json" {
			out := make([]httpapi.UserPlugin, len(plugins))
			for i, p := range plugins {
				out[i] = httpapi.FromUserPlugin(p)
			}
			return writeIndentedJSON(opts.stdout, out)
		}
		return writeUserPluginsText(opts.stdout, plugins)
	case "enable", "disable", "inherit":
		var enabled *bool
		text := fmt.Sprintf("Plugin %s now inherits its state for %s", pos[1], scope)
		if action != "inherit" {
			b := action == "enable"
			enabled = &b
			text = fmt.Sprintf("Plugin %s %sd for %s", pos[1], action, scope)
		}
		if err := client.SetUserPluginEnabled(ctx, user, networkID, pos[1], enabled); err != nil {
			return err
		}
		updated["plugin"] = pos[1]
		updated["enabled"] = enabled
		return formatActionResult(opts.stdout, opts.output, text, updated)
	case "set":
		if err := client.SetUserPluginSettings(ctx, user, networkID, pos[1], values); err != nil {
			return err
		}
		keys := make([]string, 0, len(values))
		for k := range values {
			keys = append(keys, k)
		}
		updated["plugin"] = pos[1]
		updated["keys"] = keys
		return formatActionResult(opts.stdout, opts.output, fmt.Sprintf("Updated %d setting(s) of plugin %s for %s", len(values), pos[1], scope), updated)
	}
	return fmt.Errorf("unknown plugin subcommand %q", action)
}

// parsePluginValues parses key=value arguments. Repeating a key builds a
// newline-separated list value; "key=" resets a setting to its default.
func parsePluginValues(args []string) (map[string]string, error) {
	values := make(map[string]string, len(args))
	for _, arg := range args {
		key, value, ok := strings.Cut(arg, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("invalid setting %q: expected key=value", arg)
		}
		if prev, dup := values[key]; dup && value != "" {
			if prev != "" {
				value = prev + "\n" + value
			}
		}
		values[key] = value
	}
	return values, nil
}

func readStdinValue(r io.Reader) (string, error) {
	if r == nil {
		return "", errors.New("no stdin available")
	}
	line, err := bufio.NewReader(io.LimitReader(r, 64<<10)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read value from stdin: %w", err)
	}
	v := strings.TrimRight(line, "\r\n")
	if v == "" {
		return "", errors.New("value from stdin is empty")
	}
	return v, nil
}

func pluginStateText(p adminapi.UserPlugin) (state, source string) {
	state = "disabled"
	if p.Enabled {
		state = "enabled"
	}
	switch {
	case p.EnabledOverride != nil:
		source = "set here"
	case p.OptIn:
		source = "inherited, opt-in"
	default:
		source = "inherited"
	}
	return state, source
}

// pluginSettingText formats a setting value for display. Secret values are
// never available: only whether one is stored.
func pluginSettingText(st adminapi.UserPluginSetting) string {
	switch {
	case st.Type == "secret":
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

func writeUserPluginsText(w io.Writer, plugins []adminapi.UserPlugin) error {
	tw := newTabWriter(w)
	fmt.Fprintln(tw, "PLUGIN\tSTATE\tSOURCE\tDESCRIPTION")
	for _, p := range plugins {
		state, source := pluginStateText(p)
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.Name, state, source, p.Description)
		for _, st := range p.Settings {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", st.Key, st.Type, pluginSettingText(st), st.Help)
		}
	}
	return tw.Flush()
}
