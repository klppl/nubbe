package adminapi

import "context"

// PluginRowAction is an action button on a panel row with preset values.
type PluginRowAction struct {
	Action string
	Label  string
	Values map[string]string
}

// PluginPanelRow is one row of a PluginPanel.
type PluginPanelRow struct {
	Cells   []string
	Actions []PluginRowAction
}

// PluginPanel is a read-only table exposed by a plugin (see plugin.Panel).
type PluginPanel struct {
	Key     string
	Title   string
	Help    string
	Columns []string
	Rows    []PluginPanelRow
	Empty   string
}

// PluginAction is an action exposed by a plugin (see plugin.Action). Fields
// reuse PluginSetting; their Scope is empty.
type PluginAction struct {
	Key       string
	LegacyKey string
	Label     string
	Help      string
	Scope     string // user, network or server
	Fields    []PluginSetting
	Confirm   string
	Danger    bool
}

// MatchesKey reports whether key names this action in a current or older form.
func (a PluginAction) MatchesKey(key string) bool {
	return a.Key == key || (a.LegacyKey != "" && a.LegacyKey == key)
}

// PluginUI holds the panels and actions of one plugin for one scope.
type PluginUI struct {
	Panels  []PluginPanel
	Actions []PluginAction
}

// PluginUIService exposes plugin panels and actions (ZNC: module web pages).
//
// The scope is given by username and networkID: username "" is the
// server-wide scope (callers must restrict it to administrators), networkID 0
// the user-wide scope, otherwise one of the user's networks.
type PluginUIService interface {
	GetPluginUI(ctx context.Context, username string, networkID int64, plugin string) (*PluginUI, error)
	// RunPluginAction runs an action and returns its user-facing message.
	RunPluginAction(ctx context.Context, username string, networkID int64, plugin, action string, values map[string]string) (string, error)
}
