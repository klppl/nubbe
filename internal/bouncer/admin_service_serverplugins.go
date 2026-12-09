package bouncer

import (
	"context"
	"fmt"
	"slices"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/plugin"
)

func (s *Server) startPlugins() error {
	s.pluginMu.Lock()
	defer s.pluginMu.Unlock()
	if err := s.pluginManager().Init(s.pluginCtx); err != nil {
		return err
	}
	s.pluginStarted = true
	return nil
}

// SetFilePlugins applies the configured plugin list and persisted admin plugins.
func (s *Server) SetFilePlugins(ctx context.Context, file []plugin.PluginConfig) error {
	s.pluginMu.Lock()
	defer s.pluginMu.Unlock()
	rows, err := s.db.ListServerPlugins(ctx)
	if err != nil {
		return err
	}
	if err := s.replacePlugins(file, rows, nil); err != nil {
		return err
	}
	s.filePlugins = make([]plugin.PluginConfig, len(file))
	for i, pc := range file {
		s.filePlugins[i] = plugin.PluginConfig{Name: pc.Name, Config: clonePluginValues(pc.Config)}
	}
	return nil
}

func clonePluginValues(cfg map[string][]string) map[string][]string {
	out := make(map[string][]string, len(cfg))
	for k, values := range cfg {
		out[k] = slices.Clone(values)
	}
	return out
}

func (s *Server) replacePlugins(file []plugin.PluginConfig, rows []database.ServerPlugin, persist func() error) error {
	if err := s.pluginCtx.Err(); err != nil {
		return err
	}
	configs := slices.Clone(file)
	for _, row := range rows {
		if slices.ContainsFunc(file, func(pc plugin.PluginConfig) bool { return pc.Name == row.Name }) {
			s.Logger.Warn("ignoring admin plugin overridden by config file", "plugin", row.Name)
			continue
		}
		configs = append(configs, plugin.PluginConfig{Name: row.Name, Config: row.Config})
	}
	old := s.pluginManager()
	var next *plugin.Manager
	if len(configs) > 0 {
		var err error
		next, err = plugin.NewManager(configs, plugin.Options{Reuse: old, Logger: s.Logger.With("component", "plugin")})
		if err != nil {
			return err
		}
		next.SetBackend(&serverPluginHost{srv: s})
		if s.pluginStarted {
			if err := next.Init(s.pluginCtx); err != nil {
				return err
			}
		}
	}
	if persist != nil {
		if err := persist(); err != nil {
			next.CancelExcept(old)
			return err
		}
	}
	s.plugins.Store(next)
	old.CancelExcept(next)
	return nil
}

func (s *adminService) ListServerPlugins(ctx context.Context) ([]adminapi.ServerPlugin, error) {
	srv := s.srv
	srv.pluginMu.Lock()
	defer srv.pluginMu.Unlock()
	rows, err := srv.db.ListServerPlugins(ctx)
	if err != nil {
		return nil, err
	}
	manager := srv.pluginManager()
	infos := []adminapi.ServerPlugin{}
	seen := make(map[string]bool)
	for _, name := range append(manager.Plugins(), plugin.DefaultRegistry.Registered()...) {
		if seen[name] {
			continue
		}
		seen[name] = true
		meta, loaded := manager.ServerMetadata(name)
		var cfg map[string][]string
		var source string
		if loaded {
			source = adminapi.PluginSourceConfig
			if i := slices.IndexFunc(rows, func(row database.ServerPlugin) bool { return row.Name == name }); i >= 0 {
				cfg, source = rows[i].Config, adminapi.PluginSourceAdmin
			}
			if i := slices.IndexFunc(srv.filePlugins, func(pc plugin.PluginConfig) bool { return pc.Name == name }); i >= 0 {
				cfg, source = srv.filePlugins[i].Config, adminapi.PluginSourceConfig
			}
		} else {
			meta, err = plugin.DefaultRegistry.ServerMetadata(name)
			if err != nil {
				return nil, err
			}
		}
		view := adminapi.ServerPluginView(meta, cfg)
		view.Loaded, view.Source, view.Disabled = loaded, source, meta.Disabled
		infos = append(infos, view)
	}

	return infos, nil
}

func (s *adminService) LoadServerPlugin(ctx context.Context, name string, cfg map[string][]string) error {
	return s.changeServerPlugin(ctx, name, cfg, "load")
}

func (s *adminService) UpdateServerPluginConfig(ctx context.Context, name string, cfg map[string][]string) error {
	return s.changeServerPlugin(ctx, name, cfg, "config")
}

// updateServerPluginOption merges a single option update (values != nil) or
// reset (values == nil) into the persisted server plugin config under pluginMu,
// preserving existing options even for untyped configurable plugins whose
// values are not returned by ListServerPlugins.
func (s *adminService) updateServerPluginOption(ctx context.Context, name, key string, values []string) (auditErr error) {
	defer func() { s.recordAudit(ctx, "server.plugin.config", name, auditErr) }()
	srv := s.srv
	srv.pluginMu.Lock()
	defer srv.pluginMu.Unlock()
	if !srv.pluginStarted {
		return adminapi.InvalidError("the server is still starting")
	}
	if slices.ContainsFunc(srv.filePlugins, func(pc plugin.PluginConfig) bool { return pc.Name == name }) {
		return adminapi.ErrForbidden
	}
	rows, err := srv.db.ListServerPlugins(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(rows, func(row database.ServerPlugin) bool { return row.Name == name })
	if i < 0 {
		return adminapi.ErrNotFound
	}
	meta, err := plugin.DefaultRegistry.ServerMetadata(name)
	if err != nil {
		return adminapi.ErrNotFound
	}
	if !meta.Configurable {
		return adminapi.InvalidError(fmt.Sprintf("plugin %q has no options", name))
	}
	isSecret := false
	if meta.Typed {
		si := slices.IndexFunc(meta.ServerSettings, func(st plugin.Setting) bool { return st.Key == key })
		if si < 0 {
			return adminapi.InvalidError(fmt.Sprintf("unknown option %q", key))
		}
		isSecret = meta.ServerSettings[si].Type == plugin.SettingSecret
	}
	previous := rows[i].Config
	cfg := clonePluginValues(previous)
	switch {
	case values != nil:
		cfg[key] = slices.Clone(values)
	case isSecret:
		cfg[key] = []string{""}
	default:
		delete(cfg, key)
	}
	cfg, err = adminapi.NormalizeServerPluginConfig(meta, cfg, previous)
	if err != nil {
		return err
	}
	row := database.ServerPlugin{Name: name, Position: rows[i].Position, Config: cfg}
	rows[i] = row
	var dbErr error
	err = srv.replacePlugins(srv.filePlugins, rows, func() error {
		dbErr = srv.db.StoreServerPlugin(ctx, row)
		return dbErr
	})
	if dbErr != nil {
		return dbErr
	}
	if err != nil {
		return adminapi.InvalidError(fmt.Sprintf("could not apply configuration for plugin %q", name))
	}
	return nil
}

func (s *adminService) UnloadServerPlugin(ctx context.Context, name string) error {
	return s.changeServerPlugin(ctx, name, nil, "unload")
}

func (s *adminService) changeServerPlugin(ctx context.Context, name string, cfg map[string][]string, operation string) (auditErr error) {
	defer func() { s.recordAudit(ctx, "server.plugin."+operation, name, auditErr) }()
	srv := s.srv
	srv.pluginMu.Lock()
	defer srv.pluginMu.Unlock()
	if !srv.pluginStarted {
		return adminapi.InvalidError("the server is still starting")
	}
	if slices.ContainsFunc(srv.filePlugins, func(pc plugin.PluginConfig) bool { return pc.Name == name }) {
		return adminapi.ErrForbidden
	}
	rows, err := srv.db.ListServerPlugins(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(rows, func(row database.ServerPlugin) bool { return row.Name == name })
	if operation == "load" && i >= 0 {
		return adminapi.InvalidError("plugin is already loaded")
	}
	if operation != "load" && i < 0 {
		return adminapi.ErrNotFound
	}
	if operation == "unload" {
		return srv.replacePlugins(srv.filePlugins, slices.Delete(rows, i, i+1), func() error {
			return srv.db.DeleteServerPlugin(ctx, name)
		})
	}
	meta, err := plugin.DefaultRegistry.ServerMetadata(name)
	if err != nil {
		return adminapi.ErrNotFound
	}
	var previous map[string][]string
	if i >= 0 {
		previous = rows[i].Config
	}
	cfg, err = adminapi.NormalizeServerPluginConfig(meta, cfg, previous)
	if err != nil {
		return err
	}

	row := database.ServerPlugin{Name: name, Config: cfg}
	if i >= 0 {
		row.Position = rows[i].Position
		rows[i] = row
	} else {
		if len(rows) > 0 {
			row.Position = rows[len(rows)-1].Position + 1
		}
		rows = append(rows, row)
	}
	var dbErr error
	err = srv.replacePlugins(srv.filePlugins, rows, func() error {
		dbErr = srv.db.StoreServerPlugin(ctx, row)
		return dbErr
	})
	if dbErr != nil {
		return dbErr
	}
	if err != nil {
		// Configure and Init errors are supplied by plugins and may contain
		// the original input, including write-only credentials.
		return adminapi.InvalidError(fmt.Sprintf("could not apply configuration for plugin %q", name))
	}
	return nil
}
