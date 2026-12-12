package adminapi

import "context"

// PluginSetting describes a setting declared by a plugin (see
// plugin.Setting).
type PluginSetting struct {
	Key       string
	LegacyKey string
	Label     string
	Help      string
	Type      string // text, number, bool, select, secret, list
	Scope     string // user or network
	Options   []string
	Default   string
}

// UserPluginSetting is a setting with its value for one user (and network).
// Values of secret settings are never returned: Value is empty and IsSet
// reports whether one is stored.
type UserPluginSetting struct {
	PluginSetting
	Value string
	IsSet bool
}

// UserPlugin describes a compiled-in plugin as seen by one user, for the
// user-wide scope or one network.
type UserPlugin struct {
	Name        string
	Description string
	OptIn       bool
	// Enabled is the effective state for the requested scope.
	Enabled bool
	// EnabledOverride is the explicit state stored for the requested scope,
	// nil if inherited (from the user-wide state or the plugin default).
	EnabledOverride *bool
	// Settings lists the settings of the requested scope: user-scoped
	// settings for networkID 0, network-scoped ones otherwise.
	Settings []UserPluginSetting
}

// UserPluginService manages per-user plugin enablement and settings (ZNC:
// per-user and per-network modules).
type UserPluginService interface {
	// ListUserPlugins lists plugins for the user-wide scope (networkID 0)
	// or one of the user's networks.
	ListUserPlugins(ctx context.Context, username string, networkID int64) ([]UserPlugin, error)
	// SetUserPluginEnabled stores the enabled state of a plugin for the
	// scope; nil removes the override.
	SetUserPluginEnabled(ctx context.Context, username string, networkID int64, plugin string, enabled *bool) error
	// SetUserPluginSettings validates and stores setting values for the
	// scope. An empty value resets a setting to its default. Either all
	// values are valid and stored, or none is.
	SetUserPluginSettings(ctx context.Context, username string, networkID int64, plugin string, values map[string]string) error
}
