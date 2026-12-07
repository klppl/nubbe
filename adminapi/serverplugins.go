package adminapi

import (
	"context"
	"maps"
	"slices"

	"github.com/klppl/nubbe/plugin"
)

const (
	PluginSourceConfig = "config"
	PluginSourceAdmin  = "admin"
)

// ServerPlugin describes a compiled-in plugin and its current server configuration.
type ServerPlugin struct {
	Name         string              `json:"name"`
	Description  string              `json:"description"`
	Loaded       bool                `json:"loaded"`
	Disabled     bool                `json:"disabled"`
	Source       string              `json:"source,omitempty"`
	Configurable bool                `json:"configurable"`
	Typed        bool                `json:"typed"`
	Settings     []plugin.Setting    `json:"settings,omitempty"`
	Values       map[string][]string `json:"values,omitempty"`
	HasSecret    map[string]bool     `json:"has_secret,omitempty"`
	Hooks        []string            `json:"hooks,omitempty"`
	Commands     []string            `json:"commands,omitempty"`
}

// ServerPluginService is available only through server administration.
type ServerPluginService interface {
	ListServerPlugins(context.Context) ([]ServerPlugin, error)
	LoadServerPlugin(context.Context, string, map[string][]string) error
	UpdateServerPluginConfig(context.Context, string, map[string][]string) error
	UnloadServerPlugin(context.Context, string) error
}

func ServerPluginView(meta plugin.ServerMetadata, cfg map[string][]string) ServerPlugin {
	view := ServerPlugin{
		Name: meta.Name, Description: meta.Description, Configurable: meta.Configurable,
		Typed: meta.Typed, Settings: slices.Clone(meta.ServerSettings), Hooks: meta.Hooks, Commands: meta.Commands,
		Values: make(map[string][]string), HasSecret: make(map[string]bool),
	}
	for i, st := range view.Settings {
		view.Settings[i].Options = slices.Clone(st.Options)
		if st.Type == plugin.SettingSecret {
			view.HasSecret[st.Key] = len(cfg[st.Key]) > 0
			view.Settings[i].Default = ""
		} else if values, ok := cfg[st.Key]; ok {
			view.Values[st.Key] = append([]string(nil), values...)
		}
	}
	return view
}

// NormalizeServerPluginConfig validates replacement fields and preserves omitted secrets.
func NormalizeServerPluginConfig(meta plugin.ServerMetadata, cfg, previous map[string][]string) (map[string][]string, error) {
	cfg = maps.Clone(cfg)
	if cfg == nil {
		cfg = make(map[string][]string)
	}
	for _, st := range meta.ServerSettings {
		if st.Type != plugin.SettingSecret {
			continue
		}
		if vals, ok := cfg[st.Key]; !ok {
			if stored, exists := previous[st.Key]; exists {
				cfg[st.Key] = stored
			}
		} else if len(vals) == 1 && vals[0] == "" {
			delete(cfg, st.Key)
		}
	}
	out, err := plugin.NormalizeServerConfig(meta, cfg)
	if err != nil {
		return nil, InvalidError(err.Error())
	}
	return out, nil
}
