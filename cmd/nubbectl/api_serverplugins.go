package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/config"
)

func runAPIServerPlugin(ctx context.Context, opts *apiOptions, args []string) error {
	const usage = "usage: nubbectl api server plugin list|load NAME [-config FILE]|unload NAME|config NAME -config FILE"
	if len(args) == 0 {
		return fmt.Errorf("%s", usage)
	}
	action := args[0]
	var expected int
	switch action {
	case "list":
		expected = 0
	case "load", "unload", "config":
		expected = 1
	default:
		return fmt.Errorf("%s", usage)
	}
	var configFile string
	pos, err := opts.parseSubCmd("nubbectl api server plugin "+action, usage, args[1:], expected, expected, func(fs *flag.FlagSet) {
		if action == "load" || action == "config" {
			fs.StringVar(&configFile, "config", "", "load plugin options from a scfg file")
		}
	})
	if err != nil {
		return err
	}
	if action == "config" && configFile == "" {
		return fmt.Errorf("%s", usage)
	}
	var cfg map[string][]string
	if configFile != "" {
		f, err := os.Open(configFile)
		if err != nil {
			return err
		}
		defer f.Close()
		cfg, err = config.ReadPluginOptions(f)
		if err != nil {
			return fmt.Errorf("invalid plugin option syntax in %q", configFile)
		}
	}
	return opts.withClient(func(client adminapi.Service) error {
		if action == "list" {
			items, err := client.ListServerPlugins(ctx)
			if err != nil {
				return err
			}
			if opts.output == "json" {
				return writeIndentedJSON(opts.stdout, items)
			}
			tw := newTabWriter(opts.stdout)
			fmt.Fprintln(tw, "NAME\tSTATUS\tSOURCE\tDESCRIPTION")
			for _, p := range items {
				state := "unloaded"
				if p.Disabled {
					state = "disabled"
				} else if p.Loaded {
					state = "loaded"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.Name, state, p.Source, p.Description)
			}
			return tw.Flush()
		}
		name := pos[0]
		switch action {
		case "load":
			err = client.LoadServerPlugin(ctx, name, cfg)
		case "config":
			err = client.UpdateServerPluginConfig(ctx, name, cfg)
		case "unload":
			err = client.UnloadServerPlugin(ctx, name)
		}
		if err != nil {
			return err
		}
		return formatActionResult(opts.stdout, opts.output, "server plugin updated", map[string]string{"name": name, "action": action})
	})
}

func runAPIServerSettings(ctx context.Context, opts *apiOptions, args []string) error {
	const usage = "usage: nubbectl api server settings show|set KEY VALUE|reset KEY"
	if len(args) == 0 {
		return fmt.Errorf("%s", usage)
	}
	action := args[0]
	counts := map[string]int{"show": 0, "set": 2, "reset": 1}
	count, ok := counts[action]
	if !ok {
		return fmt.Errorf("%s", usage)
	}
	flags := args[1:]
	if action == "set" && len(flags) > 1 && flags[len(flags)-1] == "-1" {
		// Treat the unlimited network limit like other positional values.
		flags = append([]string(nil), flags[:len(flags)-1]...)
		if !slices.Contains(flags, "--") {
			flags = append(flags, "--")
		}
		flags = append(flags, "-1")
	}
	return opts.runSubCmd("nubbectl api server settings "+action, usage, flags, count, count, nil, func(client adminapi.Service, pos []string) error {
		if action == "show" {
			settings, err := client.GetServerSettings(ctx)
			if err != nil {
				return err
			}
			if opts.output == "json" {
				return writeIndentedJSON(opts.stdout, settings)
			}
			tw := newTabWriter(opts.stdout)
			fmt.Fprintln(tw, "SETTING\tVALUE\tSOURCE")
			for _, setting := range settings {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", setting.Key, strings.ReplaceAll(setting.Value, "\n", " / "), setting.Source)
			}
			return tw.Flush()
		}
		var err error
		if action == "set" {
			err = client.UpdateServerSetting(ctx, pos[0], pos[1])
		} else {
			err = client.ResetServerSetting(ctx, pos[0])
		}
		if err != nil {
			return err
		}
		return formatActionResult(opts.stdout, opts.output, "server setting updated", map[string]string{"key": pos[0], "action": action})
	})
}
