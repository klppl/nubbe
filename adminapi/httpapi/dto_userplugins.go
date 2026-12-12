package httpapi

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/klppl/nubbe/adminapi"
)

type PluginSetting struct {
	Key       string   `json:"key"`
	LegacyKey string   `json:"legacy_key,omitempty"`
	Label     string   `json:"label,omitempty"`
	Help      string   `json:"help,omitempty"`
	Type      string   `json:"type"`
	Scope     string   `json:"scope"`
	Options   []string `json:"options,omitempty"`
	Default   string   `json:"default,omitempty"`
}

// UserPluginSetting is a setting with its stored value. Value is always empty
// for secret settings; IsSet reports whether a value is stored.
type UserPluginSetting struct {
	PluginSetting
	Value string `json:"value"`
	IsSet bool   `json:"is_set"`
}

type UserPlugin struct {
	Name            string              `json:"name"`
	Description     string              `json:"description,omitempty"`
	OptIn           bool                `json:"opt_in"`
	Enabled         bool                `json:"enabled"`
	EnabledOverride *bool               `json:"enabled_override"`
	Settings        []UserPluginSetting `json:"settings"`
}

// NullableBool is a JSON boolean which may be null. Set reports whether the
// field was present at all.
type NullableBool struct {
	Set   bool
	Value *bool
}

func (b *NullableBool) UnmarshalJSON(data []byte) error {
	b.Set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		b.Value = nil
		return nil
	}
	var v bool
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	b.Value = &v
	return nil
}

func (b NullableBool) MarshalJSON() ([]byte, error) {
	return json.Marshal(b.Value)
}

// SetUserPluginEnabledRequest is the body of PUT .../plugins/{name}/enabled:
// true or false store an override, null removes it.
type SetUserPluginEnabledRequest struct {
	Enabled NullableBool `json:"enabled"`
}

func FromUserPlugin(p adminapi.UserPlugin) UserPlugin {
	out := UserPlugin{
		Name:            p.Name,
		Description:     p.Description,
		OptIn:           p.OptIn,
		Enabled:         p.Enabled,
		EnabledOverride: p.EnabledOverride,
		Settings:        make([]UserPluginSetting, len(p.Settings)),
	}
	for i, st := range p.Settings {
		ps := PluginSetting(st.PluginSetting)
		ps.Options = slices.Clone(ps.Options)
		value := st.Value
		if st.Type == "secret" {
			value = ""
		}
		out.Settings[i] = UserPluginSetting{PluginSetting: ps, Value: value, IsSet: st.IsSet}
	}
	return out
}

func (p UserPlugin) toAPI() adminapi.UserPlugin {
	out := adminapi.UserPlugin{
		Name:            p.Name,
		Description:     p.Description,
		OptIn:           p.OptIn,
		Enabled:         p.Enabled,
		EnabledOverride: p.EnabledOverride,
	}
	for _, st := range p.Settings {
		ps := adminapi.PluginSetting(st.PluginSetting)
		ps.Options = slices.Clone(ps.Options)
		out.Settings = append(out.Settings, adminapi.UserPluginSetting{PluginSetting: ps, Value: st.Value, IsSet: st.IsSet})
	}
	return out
}
