package plugin

import (
	"fmt"
	"slices"
	"strings"
)

// ServerSettingsProvider describes the options accepted by Configure.
// Scope is ignored for server settings.
type ServerSettingsProvider interface {
	ServerSettings() []Setting
}

func newPluginEntry(reg *Registry, pc PluginConfig, configure bool) (*pluginEntry, error) {
	factory, ok := reg.Lookup(pc.Name)
	if !ok {
		names := reg.Registered()
		if len(names) == 0 {
			return nil, fmt.Errorf("plugin: unknown plugin %q (no plugins compiled into this build)", pc.Name)
		}
		return nil, fmt.Errorf("plugin: unknown plugin %q (available plugins: %s)", pc.Name, strings.Join(names, ", "))
	}
	p := factory()
	if p == nil {
		return nil, fmt.Errorf("plugin: factory for %q returned nil", pc.Name)
	}
	if configure {
		if c, ok := p.(Configurable); ok {
			if err := c.Configure(cloneConfig(pc.Config)); err != nil {
				return nil, fmt.Errorf("plugin: configuring %q: %w", pc.Name, err)
			}
		} else if len(pc.Config) > 0 {
			return nil, fmt.Errorf("plugin: %q does not accept configuration", pc.Name)
		}
	}
	e := &pluginEntry{name: pc.Name, plugin: p, config: cloneConfig(pc.Config)}
	if err := e.loadMeta(p); err != nil {
		return nil, fmt.Errorf("plugin: %q: %w", pc.Name, err)
	}
	if err := validateActions(e); err != nil {
		return nil, fmt.Errorf("plugin: %q: %w", pc.Name, err)
	}
	hasUserHooks := false
	hasAuthHook := false
	if _, ok := p.(UpstreamMessageHook); ok {
		e.hooks = append(e.hooks, "upstream-message")
		hasUserHooks = true
	}
	if _, ok := p.(UpstreamSendHook); ok {
		e.hooks = append(e.hooks, "upstream-send")
		hasUserHooks = true
	}
	if _, ok := p.(DownstreamSendHook); ok {
		e.hooks = append(e.hooks, "downstream-send")
		hasUserHooks = true
	}
	if _, ok := p.(DownstreamMessageHook); ok {
		e.hooks = append(e.hooks, "downstream-message")
		hasUserHooks = true
	}
	if _, ok := p.(ConnectionHook); ok {
		e.hooks = append(e.hooks, "connection")
		hasUserHooks = true
	}
	if _, ok := p.(AuthHook); ok {
		e.hooks = append(e.hooks, "auth")
		hasAuthHook = true
	}
	hasNonAdminCmd := false
	if cp, ok := p.(CommandProvider); ok {
		for _, cmd := range cp.Commands() {
			if cmd.Name == "" || cmd.Handler == nil {
				return nil, fmt.Errorf("plugin: %q registered an invalid command", pc.Name)
			}
			if !cmd.Admin {
				hasNonAdminCmd = true
			}
			e.commands = append(e.commands, cmd.Name)
			e.commandDefs = append(e.commandDefs, cmd)
		}
	}
	hasServerActions := false
	hasUserOrNetActions := false
	if ap, ok := p.(ActionProvider); ok {
		for _, a := range ap.Actions() {
			if a.Scope == ScopeServer {
				hasServerActions = true
			} else {
				hasUserOrNetActions = true
			}
		}
	}
	e.serverOnly = (hasAuthHook || hasServerActions) && !hasUserHooks && len(e.settings) == 0 && !hasNonAdminCmd && !hasUserOrNetActions
	if provider, ok := p.(ServerSettingsProvider); ok {
		e.typedServerSettings = true
		seen := make(map[string]bool)
		for _, st := range provider.ServerSettings() {
			if st.Key == "" || strings.ContainsAny(st.Key, " \t\r\n") || seen[st.Key] {
				return nil, fmt.Errorf("plugin: %q: invalid or duplicate server setting key %q", pc.Name, st.Key)
			}
			seen[st.Key] = true
			st.Scope = ""
			if st.Type == "" {
				st.Type = SettingText
			}
			switch st.Type {
			case SettingText, SettingNumber, SettingBool, SettingSelect, SettingSecret, SettingList:
			default:
				return nil, fmt.Errorf("plugin: %q: unsupported server setting type %q", pc.Name, st.Type)
			}
			if st.Default != "" {
				if _, err := normalizeSettingValue(st, st.Default); err != nil {
					return nil, fmt.Errorf("plugin: %q: invalid default for server setting %q", pc.Name, st.Key)
				}
			}
			st.Options = slices.Clone(st.Options)
			e.serverSettings = append(e.serverSettings, st)
		}
	}
	return e, nil
}

type ServerMetadata struct {
	Info
	Typed          bool
	Configurable   bool
	ServerSettings []Setting
}

func (r *Registry) ServerMetadata(name string) (ServerMetadata, error) {
	e, err := newPluginEntry(r, PluginConfig{Name: name}, false)
	if err != nil {
		return ServerMetadata{}, err
	}
	return e.serverMetadata(), nil
}

// ServerMetadata reports metadata for a loaded instance.
func (m *Manager) ServerMetadata(name string) (ServerMetadata, bool) {
	if m == nil || m.byName[name] == nil {
		return ServerMetadata{}, false
	}
	return m.byName[name].serverMetadata(), true
}

func (e *pluginEntry) serverMetadata() ServerMetadata {
	_, configurable := e.plugin.(Configurable)
	return ServerMetadata{
		Info: Info{
			Name:        e.name,
			Description: e.description,
			Hooks:       slices.Clone(e.hooks),
			Commands:    slices.Clone(e.commands),
			Settings:    slices.Clone(e.settings),
			OptIn:       e.optIn,
			ServerOnly:  e.serverOnly,
			Disabled:    e.disabled.Load(),
		},
		Typed: e.typedServerSettings, Configurable: configurable,
		ServerSettings: slices.Clone(e.serverSettings),
	}
}

// NormalizeServerConfig validates a typed config. Missing fields use plugin defaults.
func NormalizeServerConfig(meta ServerMetadata, cfg map[string][]string) (map[string][]string, error) {
	if !meta.Typed {
		return cloneConfig(cfg), nil
	}
	out := make(map[string][]string)
	for key, values := range cfg {
		var setting *Setting
		for i := range meta.ServerSettings {
			if meta.ServerSettings[i].Key == key {
				setting = &meta.ServerSettings[i]
				break
			}
		}
		if setting == nil {
			return nil, fmt.Errorf("unknown option %q", key)
		}
		if setting.Type == SettingList {
			value, _ := normalizeSettingValue(*setting, strings.Join(values, "\n"))
			if value != "" {
				out[key] = strings.Split(value, "\n")
			}
			continue
		}
		if len(values) != 1 {
			return nil, fmt.Errorf("%s requires one value", key)
		}
		value, err := normalizeSettingValue(*setting, values[0])
		if err != nil {
			return nil, fmt.Errorf("invalid value for %s", key)
		}
		out[key] = []string{value}
	}
	return out, nil
}

// CancelExcept stops plugin contexts for entries absent from the retained manager.
// Callpoints must serialize this with Init.
func (m *Manager) CancelExcept(retained *Manager) {
	if m == nil {
		return
	}
	for _, e := range m.entries {
		if retained != nil && retained.byName[e.name] == e {
			continue
		}
		if e.cancel != nil {
			e.cancel()
			e.cancel = nil
		}
	}
}
