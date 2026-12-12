package plugin

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// This file defines plugin panels (read-only tables) and actions (buttons with
// optional form fields), which the web admin UI, the JSON API and nubbectl
// render generically, like ZNC module pages.

// ScopeServer marks server-wide panels and actions (admin only). Settings
// never use it.
const ScopeServer Scope = "server"

// ErrUnknownAction is returned by RunAction for undeclared actions.
var ErrUnknownAction = errors.New("unknown action")

// Action declares something a user (or admin) can trigger from the UI, e.g.
// "unban an IP" or "log in now".
type Action struct {
	Key string
	// LegacyKey is a previous key accepted for an already rendered form.
	LegacyKey string
	Label     string
	Help      string
	Scope     Scope // user, network or server
	// Fields are the form inputs; Setting.Scope is ignored for fields.
	Fields []Setting
	// Confirm, if set, is shown before running the action.
	Confirm string
	// Danger marks destructive actions.
	Danger bool
}

// RowAction is an action button attached to a panel row, with preset field
// values (e.g. the IP of a ban).
type RowAction struct {
	Action string // Action.Key
	Label  string // defaults to the action's label
	Values map[string]string
}

// PanelRow is one row of a Panel.
type PanelRow struct {
	Cells   []string
	Actions []RowAction
}

// Panel is a read-only table shown on a plugin's page.
type Panel struct {
	Key     string
	Title   string
	Help    string
	Columns []string
	Rows    []PanelRow
	// Empty is shown when there are no rows.
	Empty string
}

// UIRequest identifies who looks at or acts on a plugin, and where.
// For ScopeServer, User and Network are empty.
type UIRequest struct {
	Scope   Scope
	User    string
	Network string
	// Admin reports whether the caller is a bouncer administrator.
	Admin bool
	// Values are the action's field values (RunAction only), already
	// validated against Action.Fields.
	Values map[string]string
}

// ActionResult is the outcome of a successful action.
type ActionResult struct {
	// Message is shown to the user, e.g. "Unbanned 192.0.2.1".
	Message string
}

// PanelProvider is implemented by plugins exposing read-only tables. Panels
// is called from web/API goroutines, not from a user event loop: it must be
// safe for concurrent use and must not block for long.
type PanelProvider interface {
	Panels(ctx context.Context, req *UIRequest) ([]Panel, error)
}

// ActionProvider is implemented by plugins exposing actions. RunAction is
// called from web/API goroutines (see PanelProvider). Return an error with a
// user-facing message on failure.
type ActionProvider interface {
	Actions() []Action
	RunAction(ctx context.Context, key string, req *UIRequest) (*ActionResult, error)
}

func (e *pluginEntry) actionsFor(scope Scope) []Action {
	ap, ok := e.plugin.(ActionProvider)
	if !ok {
		return nil
	}
	var out []Action
	for _, a := range ap.Actions() {
		as := a.Scope
		if as == "" {
			as = ScopeUser
		}
		if as == scope {
			a.Scope = as
			out = append(out, a)
		}
	}
	return out
}

func (m *Manager) entryForUI(name string, req *UIRequest) (*pluginEntry, error) {
	if m == nil {
		return nil, fmt.Errorf("unknown plugin %q", name)
	}
	e, ok := m.byName[name]
	if !ok {
		return nil, fmt.Errorf("unknown plugin %q", name)
	}
	if e.disabled.Load() {
		return nil, fmt.Errorf("plugin %q is disabled after repeated failures", name)
	}
	switch req.Scope {
	case ScopeServer:
		if !req.Admin {
			return nil, fmt.Errorf("server plugin actions require an administrator")
		}
		req.User, req.Network = "", ""
	case ScopeUser, ScopeNetwork:
		if req.User == "" {
			return nil, fmt.Errorf("a user is required")
		}
		if req.Scope == ScopeNetwork && req.Network == "" {
			return nil, fmt.Errorf("a network is required")
		}
		if req.Scope == ScopeUser {
			req.Network = ""
		}
		if !e.enabledFor(req.User, req.Network) {
			return nil, fmt.Errorf("plugin %q is not enabled", name)
		}
	default:
		return nil, fmt.Errorf("unknown scope %q", req.Scope)
	}
	return e, nil
}

// PluginUI returns the panels and actions of the named plugin for req's
// scope. Plugins without panels or actions return nil slices.
func (m *Manager) PluginUI(ctx context.Context, name string, req UIRequest) (panels []Panel, actions []Action, err error) {
	e, err := m.entryForUI(name, &req)
	if err != nil {
		return nil, nil, err
	}
	actions = e.actionsFor(req.Scope)
	pp, ok := e.plugin.(PanelProvider)
	if !ok {
		return nil, actions, nil
	}
	defer func() {
		if r := recover(); r != nil {
			m.recordPanic(e, "Panels", r)
			panels, err = nil, fmt.Errorf("plugin %q failed unexpectedly", name)
		}
	}()
	panels, err = pp.Panels(ctx, &req)
	return panels, actions, err
}

// RunAction validates values against the action's fields and runs it.
func (m *Manager) RunAction(ctx context.Context, name, key string, req UIRequest) (res *ActionResult, err error) {
	e, err := m.entryForUI(name, &req)
	if err != nil {
		return nil, err
	}
	var action *Action
	for _, a := range e.actionsFor(req.Scope) {
		if a.Key == key || (a.LegacyKey != "" && a.LegacyKey == key) {
			action = &a
			break
		}
	}
	if action == nil {
		return nil, fmt.Errorf("%w %q for plugin %q", ErrUnknownAction, key, name)
	}

	values := make(map[string]string, len(action.Fields))
	for _, f := range action.Fields {
		v := req.Values[f.Key]
		if v == "" {
			v = f.Default
		}
		if v != "" {
			if v, err = normalizeSettingValue(f, v); err != nil {
				return nil, fmt.Errorf("%s: %w", fieldLabel(f), err)
			}
		}
		values[f.Key] = v
	}
	for k := range req.Values {
		if _, ok := values[k]; !ok {
			return nil, fmt.Errorf("unknown field %q", k)
		}
	}
	req.Values = values

	defer func() {
		if r := recover(); r != nil {
			m.recordPanic(e, "RunAction:"+key, r)
			res, err = nil, fmt.Errorf("plugin %q action %q failed unexpectedly", name, key)
		}
	}()
	res, err = e.plugin.(ActionProvider).RunAction(ctx, action.Key, &req)
	if err == nil && res == nil {
		res = &ActionResult{}
	}
	return res, err
}

func fieldLabel(f Setting) string {
	if f.Label != "" {
		return f.Label
	}
	return f.Key
}

func validateActions(e *pluginEntry) error {
	ap, ok := e.plugin.(ActionProvider)
	if !ok {
		return nil
	}
	seen := make(map[string]bool)
	for _, a := range ap.Actions() {
		if a.Key == "" || strings.ContainsAny(a.Key, " \t\r\n/") {
			return fmt.Errorf("invalid action key %q", a.Key)
		}
		scope := a.Scope
		if scope == "" {
			scope = ScopeUser
		}
		id := string(scope) + "/" + a.Key
		if seen[id] {
			return fmt.Errorf("action %q declared twice", a.Key)
		}
		seen[id] = true
		if alias := a.LegacyKey; alias != "" {
			aliasID := string(scope) + "/" + alias
			if strings.ContainsAny(alias, " \t\r\n/") || seen[aliasID] {
				return fmt.Errorf("invalid or duplicate legacy action key %q", alias)
			}
			seen[aliasID] = true
		}
		switch scope {
		case ScopeUser, ScopeNetwork, ScopeServer:
		default:
			return fmt.Errorf("action %q: unknown scope %q", a.Key, a.Scope)
		}
		fields := make(map[string]bool)
		for _, f := range a.Fields {
			if f.Key == "" || strings.ContainsAny(f.Key, " \t\r\n") || fields[f.Key] {
				return fmt.Errorf("action %q: invalid or duplicate field %q", a.Key, f.Key)
			}
			fields[f.Key] = true
			field := f
			if field.Type == "" {
				field.Type = SettingText
			}
			switch field.Type {
			case SettingText, SettingNumber, SettingBool, SettingSelect, SettingSecret, SettingList:
			default:
				return fmt.Errorf("action %q field %q: unknown type %q", a.Key, field.Key, field.Type)
			}
			if field.Default != "" {
				if _, err := normalizeSettingValue(field, field.Default); err != nil {
					return fmt.Errorf("action %q field %q: invalid default: %w", a.Key, field.Key, err)
				}
			}
		}
	}
	return nil
}
