package memory

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/klppl/nubbe/adminapi"
)

// PluginDecl declares a fake plugin served by the per-user plugin methods,
// mirroring what a compiled-in plugin declares in the real server.
type PluginDecl struct {
	Name        string
	Description string
	OptIn       bool
	Settings    []adminapi.PluginSetting // Type defaults to text, Scope to user
}

type userPluginKey struct {
	user      string
	networkID int64
	plugin    string
	key       string
}

// enabledKey mirrors plugin.EnabledKey.
const enabledKey = "enabled"

func clonePluginDecls(decls []PluginDecl) []PluginDecl {
	out := make([]PluginDecl, len(decls))
	for i, d := range decls {
		d.Settings = slices.Clone(d.Settings)
		for j := range d.Settings {
			st := &d.Settings[j]
			st.Options = slices.Clone(st.Options)
			if st.Type == "" {
				st.Type = "text"
			}
			if st.Scope == "" {
				st.Scope = "user"
			}
		}
		out[i] = d
	}
	return out
}

// SetUserPluginValue stores a raw setting value (or the "enabled" override)
// without validation, e.g. to seed previews. networkID 0 is user-wide.
func (s *Service) SetUserPluginValue(username string, networkID int64, plugin, key, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userPluginValues[userPluginKey{username, networkID, plugin, key}] = value
}

// userPluginScope checks the user and network. It must be called with s.mu
// held.
func (s *Service) userPluginScope(ctx context.Context, username string, networkID int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(s.userPlugins) == 0 {
		return adminapi.InvalidError("no plugins are loaded on this server")
	}
	u := s.users[username]
	if u == nil || networkID < 0 || (networkID != 0 && u.networks[networkID] == nil) {
		return adminapi.ErrNotFound
	}
	return nil
}

func (s *Service) findPluginDecl(name string) (*PluginDecl, error) {
	for i := range s.userPlugins {
		if s.userPlugins[i].Name == name {
			return &s.userPlugins[i], nil
		}
	}
	return nil, fmt.Errorf("unknown plugin %q: %w", name, adminapi.ErrNotFound)
}

func scopeName(networkID int64) string {
	if networkID == 0 {
		return "user"
	}
	return "network"
}

// pluginEnabled returns the effective state; it must be called with s.mu held.
func (s *Service) pluginEnabled(username string, networkID int64, d *PluginDecl) bool {
	if networkID != 0 {
		if v, ok := s.userPluginValues[userPluginKey{username, networkID, d.Name, enabledKey}]; ok {
			return v == "true"
		}
	}
	if v, ok := s.userPluginValues[userPluginKey{username, 0, d.Name, enabledKey}]; ok {
		return v == "true"
	}
	return !d.OptIn
}

func (s *Service) ListUserPlugins(ctx context.Context, username string, networkID int64) ([]adminapi.UserPlugin, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.userPluginScope(ctx, username, networkID); err != nil {
		return nil, err
	}
	scope := scopeName(networkID)
	out := make([]adminapi.UserPlugin, 0, len(s.userPlugins))
	for i := range s.userPlugins {
		d := &s.userPlugins[i]
		up := adminapi.UserPlugin{
			Name:        d.Name,
			Description: d.Description,
			OptIn:       d.OptIn,
			Enabled:     s.pluginEnabled(username, networkID, d),
		}
		if v, ok := s.userPluginValues[userPluginKey{username, networkID, d.Name, enabledKey}]; ok {
			b := v == "true"
			up.EnabledOverride = &b
		}
		for _, st := range d.Settings {
			if st.Scope != scope {
				continue
			}
			st.Options = slices.Clone(st.Options)
			v, ok := s.userPluginValues[userPluginKey{username, networkID, d.Name, st.Key}]
			ups := adminapi.UserPluginSetting{PluginSetting: st, IsSet: ok}
			if st.Type != "secret" {
				ups.Value = v
			}
			up.Settings = append(up.Settings, ups)
		}
		out = append(out, up)
	}
	return out, nil
}

func (s *Service) SetUserPluginEnabled(ctx context.Context, username string, networkID int64, plugin string, enabled *bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.userPluginScope(ctx, username, networkID); err != nil {
		return err
	}
	if _, err := s.findPluginDecl(plugin); err != nil {
		return err
	}
	k := userPluginKey{username, networkID, plugin, enabledKey}
	if enabled == nil {
		delete(s.userPluginValues, k)
	} else {
		s.userPluginValues[k] = strconv.FormatBool(*enabled)
	}
	return nil
}

func (s *Service) SetUserPluginSettings(ctx context.Context, username string, networkID int64, plugin string, values map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.userPluginScope(ctx, username, networkID); err != nil {
		return err
	}
	d, err := s.findPluginDecl(plugin)
	if err != nil {
		return err
	}
	scope := scopeName(networkID)
	normalized := make(map[string]string, len(values))
	for _, key := range slices.Sorted(maps.Keys(values)) {
		i := slices.IndexFunc(d.Settings, func(st adminapi.PluginSetting) bool { return st.Key == key })
		if i < 0 {
			return adminapi.InvalidError(fmt.Sprintf("plugin %q has no setting %q", plugin, key))
		}
		st := d.Settings[i]
		if st.Scope != scope {
			return adminapi.InvalidError(fmt.Sprintf("setting %q is not a %s setting", key, scope))
		}
		v, err := normalizeValue(st, values[key])
		if err != nil {
			return adminapi.InvalidError(fmt.Sprintf("setting %q: %v", key, err))
		}
		normalized[key] = v
	}
	for key, v := range normalized {
		k := userPluginKey{username, networkID, plugin, key}
		if v == "" {
			delete(s.userPluginValues, k)
		} else {
			s.userPluginValues[k] = v
		}
	}
	return nil
}

// normalizeValue mirrors the plugin package's validation.
func normalizeValue(st adminapi.PluginSetting, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	switch st.Type {
	case "number":
		n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil {
			return "", fmt.Errorf("%q is not a number", value)
		}
		return strconv.FormatInt(n, 10), nil
	case "bool":
		b, err := strconv.ParseBool(strings.TrimSpace(value))
		if err != nil {
			return "", fmt.Errorf("%q is not a boolean", value)
		}
		return strconv.FormatBool(b), nil
	case "select":
		if !slices.Contains(st.Options, value) {
			return "", fmt.Errorf("%q is not one of %s", value, strings.Join(st.Options, ", "))
		}
		return value, nil
	case "list":
		var lines []string
		for _, l := range strings.Split(strings.ReplaceAll(value, "\r\n", "\n"), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				lines = append(lines, l)
			}
		}
		return strings.Join(lines, "\n"), nil
	default:
		if strings.ContainsAny(value, "\r\n") {
			return "", fmt.Errorf("value must be a single line")
		}
		return value, nil
	}
}
