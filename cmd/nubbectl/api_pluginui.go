package main

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
)

// runAPIPluginUI implements "nubbectl api plugin ui|run": plugin panels and
// actions. Without a user (or with -server) they target the server scope.
func runAPIPluginUI(ctx context.Context, opts *apiOptions, action string, args []string) error {
	fs := newSubFlagSet("nubbectl api plugin "+action, opts.stderr)
	opts.addCommonFlags(fs)
	var networkID int64
	fs.Int64Var(&networkID, "network", 0, "network ID (default: user-wide scope)")
	var server bool
	fs.BoolVar(&server, "server", false, "use the server-wide scope")
	var stdinKey string
	usage := "[<user>] <plugin> [-network ID] [-server]"
	if action == "run" {
		fs.StringVar(&stdinKey, "stdin", "", "read the value of this field from stdin (for secrets)")
		usage = "[<user>] <plugin> <action> [key=value...] [-stdin KEY] [-network ID] [-server]"
	}
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	usageErr := fmt.Errorf("usage: nubbectl api plugin %s %s", action, usage)

	// Positional arguments before the first key=value.
	names := pos
	for i, p := range pos {
		if strings.Contains(p, "=") {
			names = pos[:i]
			break
		}
	}
	kv := pos[len(names):]
	if action == "ui" && len(kv) > 0 {
		return usageErr
	}
	want := 2 // user and plugin
	if action == "run" {
		want = 3
	}
	switch {
	case len(names) == want-1:
		server = true
	case len(names) == want && !server:
	default:
		return usageErr
	}
	if networkID < 0 {
		return fmt.Errorf("invalid network ID %d", networkID)
	}
	if server && networkID != 0 {
		return fmt.Errorf("-network cannot be used with the server scope")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	user := ""
	if !server {
		user, names = names[0], names[1:]
	}
	plugin := names[0]

	var values map[string]string
	if action == "run" {
		if values, err = parsePluginValues(kv); err != nil {
			return err
		}
		if stdinKey != "" {
			if _, dup := values[stdinKey]; dup {
				return fmt.Errorf("field %q given both as an argument and with -stdin", stdinKey)
			}
			v, err := readStdinValue(opts.stdin)
			if err != nil {
				return err
			}
			values[stdinKey] = v
		}
	}

	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	if action == "ui" {
		ui, err := client.GetPluginUI(ctx, user, networkID, plugin)
		if err != nil {
			return err
		}
		if opts.output == "json" {
			return writeIndentedJSON(opts.stdout, httpapi.FromPluginUI(*ui))
		}
		return writePluginUIText(opts.stdout, ui)
	}

	key := names[1]
	msg, err := client.RunPluginAction(ctx, user, networkID, plugin, key, values)
	if err != nil {
		return err
	}
	text := msg
	if text == "" {
		text = fmt.Sprintf("Ran %s %s", plugin, key)
	}
	return formatActionResult(opts.stdout, opts.output, text, httpapi.PluginActionResult{Message: msg})
}

// formatRowAction formats a row action as the arguments of "plugin run".
func formatRowAction(ra adminapi.PluginRowAction) string {
	parts := []string{ra.Action}
	for _, k := range slices.Sorted(maps.Keys(ra.Values)) {
		parts = append(parts, k+"="+ra.Values[k])
	}
	return strings.Join(parts, " ")
}

func writePluginUIText(w io.Writer, ui *adminapi.PluginUI) error {
	if len(ui.Panels) == 0 && len(ui.Actions) == 0 {
		_, err := fmt.Fprintln(w, "No panels or actions.")
		return err
	}
	for i, p := range ui.Panels {
		if i > 0 {
			fmt.Fprintln(w)
		}
		title := p.Title
		if title == "" {
			title = p.Key
		}
		fmt.Fprintf(w, "== %s ==\n", title)
		if p.Help != "" {
			fmt.Fprintln(w, p.Help)
		}
		if len(p.Rows) == 0 {
			empty := p.Empty
			if empty == "" {
				empty = "(empty)"
			}
			fmt.Fprintln(w, empty)
			continue
		}
		hasActions := false
		for _, r := range p.Rows {
			hasActions = hasActions || len(r.Actions) > 0
		}
		tw := newTabWriter(w)
		header := make([]string, len(p.Columns))
		for j, c := range p.Columns {
			header[j] = strings.ToUpper(c)
		}
		if hasActions {
			header = append(header, "ACTIONS")
		}
		fmt.Fprintln(tw, strings.Join(header, "\t"))
		for _, r := range p.Rows {
			cells := make([]string, len(r.Cells))
			for j, c := range r.Cells {
				cells[j] = strings.ReplaceAll(c, "\n", " ")
			}
			if hasActions {
				var acts []string
				for _, ra := range r.Actions {
					acts = append(acts, formatRowAction(ra))
				}
				cells = append(cells, strings.Join(acts, "; "))
			}
			fmt.Fprintln(tw, strings.Join(cells, "\t"))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	if len(ui.Actions) > 0 {
		if len(ui.Panels) > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintln(w, "Actions:")
		tw := newTabWriter(w)
		for _, a := range ui.Actions {
			var notes []string
			if a.Danger {
				notes = append(notes, "[danger]")
			}
			if a.Confirm != "" {
				notes = append(notes, "confirm: "+a.Confirm)
			}
			if a.Help != "" {
				notes = append(notes, a.Help)
			}
			label := a.Label
			if label == "" {
				label = a.Key
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\n", a.Key, label, strings.Join(notes, " "))
			for _, f := range a.Fields {
				detail := f.Type
				if len(f.Options) > 0 {
					detail += " (" + strings.Join(f.Options, "|") + ")"
				}
				if f.Default != "" && f.Type != "secret" {
					detail += " default " + f.Default
				}
				help := f.Help
				if help == "" && f.Label != "" {
					help = f.Label
				}
				fmt.Fprintf(tw, "    %s=\t%s\t%s\n", f.Key, detail, help)
			}
		}
		return tw.Flush()
	}
	return nil
}
