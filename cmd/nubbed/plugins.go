package main

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/klppl/nubbe/plugin"

	// Compiled-in plugins enabled in this build.
	_ "github.com/klppl/nubbe/plugins/autoreply"
	_ "github.com/klppl/nubbe/plugins/clientnotify"
	_ "github.com/klppl/nubbe/plugins/fail2ban"
	_ "github.com/klppl/nubbe/plugins/fish"
	_ "github.com/klppl/nubbe/plugins/highlight"
	_ "github.com/klppl/nubbe/plugins/ignore"
	_ "github.com/klppl/nubbe/plugins/nickserv"
	_ "github.com/klppl/nubbe/plugins/qauth"
	_ "github.com/klppl/nubbe/plugins/watch"
	_ "github.com/klppl/nubbe/plugins/webhook"
)

func initPlugins(configs []plugin.PluginConfig, log *slog.Logger) (*plugin.Manager, error) {
	return initPluginsFromRegistry(plugin.DefaultRegistry, configs, log)
}

func initPluginsFromRegistry(reg *plugin.Registry, configs []plugin.PluginConfig, log *slog.Logger) (*plugin.Manager, error) {
	if len(configs) == 0 {
		return nil, nil
	}
	for _, pc := range configs {
		if _, ok := reg.Lookup(pc.Name); !ok {
			available := reg.Registered()
			if len(available) == 0 {
				return nil, fmt.Errorf("unknown plugin %q (no plugins compiled into this build)", pc.Name)
			}
			return nil, fmt.Errorf("unknown plugin %q (available plugins: %s)", pc.Name, strings.Join(available, ", "))
		}
	}
	mgr, err := plugin.NewManager(configs, plugin.Options{
		Registry: reg,
		Logger:   log.With("component", "plugin"),
	})
	if err != nil {
		return nil, err
	}
	log.Info("enabled plugins", "plugins", mgr.Plugins())
	return mgr, nil
}

func pluginConfigsEqual(a, b []plugin.PluginConfig) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name {
			return false
		}
		if len(a[i].Config) != len(b[i].Config) {
			return false
		}
		for k, av := range a[i].Config {
			bv, ok := b[i].Config[k]
			if !ok || !slices.Equal(av, bv) {
				return false
			}
		}
	}
	return true
}
