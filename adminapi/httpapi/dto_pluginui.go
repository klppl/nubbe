package httpapi

import (
	"maps"
	"slices"

	"github.com/klppl/nubbe/adminapi"
)

type PluginRowAction struct {
	Action string            `json:"action"`
	Label  string            `json:"label,omitempty"`
	Values map[string]string `json:"values,omitempty"`
}

type PluginPanelRow struct {
	Cells   []string          `json:"cells"`
	Actions []PluginRowAction `json:"actions,omitempty"`
}

type PluginPanel struct {
	Key     string           `json:"key"`
	Title   string           `json:"title,omitempty"`
	Help    string           `json:"help,omitempty"`
	Columns []string         `json:"columns"`
	Rows    []PluginPanelRow `json:"rows"`
	Empty   string           `json:"empty,omitempty"`
}

// PluginAction is an action of a plugin. Fields reuse PluginSetting with an
// empty scope; secret fields never carry a default.
type PluginAction struct {
	Key       string          `json:"key"`
	LegacyKey string          `json:"legacy_key,omitempty"`
	Label     string          `json:"label,omitempty"`
	Help      string          `json:"help,omitempty"`
	Scope     string          `json:"scope"`
	Fields    []PluginSetting `json:"fields"`
	Confirm   string          `json:"confirm,omitempty"`
	Danger    bool            `json:"danger,omitempty"`
}

// PluginUI is the body of GET .../plugins/{name}/ui.
type PluginUI struct {
	Panels  []PluginPanel  `json:"panels"`
	Actions []PluginAction `json:"actions"`
}

// PluginActionResult is the body of POST .../plugins/{name}/actions/{action}.
type PluginActionResult struct {
	Message string `json:"message"`
}

func FromPluginUI(ui adminapi.PluginUI) PluginUI {
	out := PluginUI{Panels: []PluginPanel{}, Actions: []PluginAction{}}
	for _, p := range ui.Panels {
		dp := PluginPanel{Key: p.Key, Title: p.Title, Help: p.Help, Columns: slices.Clone(p.Columns), Rows: []PluginPanelRow{}, Empty: p.Empty}
		if dp.Columns == nil {
			dp.Columns = []string{}
		}
		for _, r := range p.Rows {
			dr := PluginPanelRow{Cells: slices.Clone(r.Cells)}
			if dr.Cells == nil {
				dr.Cells = []string{}
			}
			for _, ra := range r.Actions {
				dr.Actions = append(dr.Actions, PluginRowAction{Action: ra.Action, Label: ra.Label, Values: maps.Clone(ra.Values)})
			}
			dp.Rows = append(dp.Rows, dr)
		}
		out.Panels = append(out.Panels, dp)
	}
	for _, a := range ui.Actions {
		da := PluginAction{Key: a.Key, LegacyKey: a.LegacyKey, Label: a.Label, Help: a.Help, Scope: a.Scope, Fields: []PluginSetting{}, Confirm: a.Confirm, Danger: a.Danger}
		for _, f := range a.Fields {
			ps := PluginSetting(f)
			ps.Options = slices.Clone(ps.Options)
			if ps.Type == "secret" {
				ps.Default = ""
			}
			da.Fields = append(da.Fields, ps)
		}
		out.Actions = append(out.Actions, da)
	}
	return out
}

func (ui PluginUI) toAPI() *adminapi.PluginUI {
	out := &adminapi.PluginUI{}
	for _, p := range ui.Panels {
		ap := adminapi.PluginPanel{Key: p.Key, Title: p.Title, Help: p.Help, Columns: slices.Clone(p.Columns), Empty: p.Empty}
		for _, r := range p.Rows {
			ar := adminapi.PluginPanelRow{Cells: slices.Clone(r.Cells)}
			for _, ra := range r.Actions {
				ar.Actions = append(ar.Actions, adminapi.PluginRowAction{Action: ra.Action, Label: ra.Label, Values: maps.Clone(ra.Values)})
			}
			ap.Rows = append(ap.Rows, ar)
		}
		out.Panels = append(out.Panels, ap)
	}
	for _, a := range ui.Actions {
		aa := adminapi.PluginAction{Key: a.Key, LegacyKey: a.LegacyKey, Label: a.Label, Help: a.Help, Scope: a.Scope, Confirm: a.Confirm, Danger: a.Danger}
		for _, f := range a.Fields {
			ps := adminapi.PluginSetting(f)
			ps.Options = slices.Clone(ps.Options)
			aa.Fields = append(aa.Fields, ps)
		}
		out.Actions = append(out.Actions, aa)
	}
	return out
}
