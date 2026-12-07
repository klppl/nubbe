package memory

import (
	"context"
	"slices"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/plugin"
)

func (s *Service) ListServerPlugins(ctx context.Context) ([]adminapi.ServerPlugin, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]adminapi.ServerPlugin, 0)
	seen := make(map[string]bool)
	for _, p := range s.plugins {
		meta, _ := plugin.DefaultRegistry.ServerMetadata(p.Name)
		meta.Name, meta.Hooks, meta.Commands = p.Name, slices.Clone(p.Hooks), slices.Clone(p.Commands)
		v := adminapi.ServerPluginView(meta, nil)
		v.Loaded, v.Source, v.Disabled = true, adminapi.PluginSourceConfig, p.Disabled
		out = append(out, v)
		seen[p.Name] = true
	}
	for _, p := range s.adminPlugins {
		if seen[p.Name] {
			continue
		}
		meta, err := plugin.DefaultRegistry.ServerMetadata(p.Name)
		if err != nil {
			return nil, err
		}
		v := adminapi.ServerPluginView(meta, p.Config)
		v.Loaded, v.Source = true, adminapi.PluginSourceAdmin
		out = append(out, v)
		seen[p.Name] = true
	}
	for _, name := range plugin.DefaultRegistry.Registered() {
		if seen[name] {
			continue
		}
		meta, err := plugin.DefaultRegistry.ServerMetadata(name)
		if err != nil {
			return nil, err
		}
		out = append(out, adminapi.ServerPluginView(meta, nil))
	}
	return out, nil
}

func (s *Service) LoadServerPlugin(ctx context.Context, name string, cfg map[string][]string) error {
	return s.changeServerPlugin(ctx, name, cfg, "load")
}

func (s *Service) UpdateServerPluginConfig(ctx context.Context, name string, cfg map[string][]string) error {
	return s.changeServerPlugin(ctx, name, cfg, "config")
}

func (s *Service) UnloadServerPlugin(ctx context.Context, name string) error {
	return s.changeServerPlugin(ctx, name, nil, "unload")
}

func (s *Service) changeServerPlugin(ctx context.Context, name string, cfg map[string][]string, action string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.plugins, func(p adminapi.PluginInfo) bool { return p.Name == name }) {
		return adminapi.ErrForbidden
	}
	i := slices.IndexFunc(s.adminPlugins, func(p plugin.PluginConfig) bool { return p.Name == name })
	if action == "load" && i >= 0 {
		return adminapi.InvalidError("plugin is already loaded")
	}
	if action != "load" && i < 0 {
		return adminapi.ErrNotFound
	}
	if action == "unload" {
		s.adminPlugins = slices.Delete(s.adminPlugins, i, i+1)
		return nil
	}
	meta, err := plugin.DefaultRegistry.ServerMetadata(name)
	if err != nil {
		return adminapi.ErrNotFound
	}
	var previous map[string][]string
	if i >= 0 {
		previous = s.adminPlugins[i].Config
	}
	cfg, err = adminapi.NormalizeServerPluginConfig(meta, cfg, previous)
	if err != nil {
		return err
	}
	next := slices.Clone(s.adminPlugins)
	p := plugin.PluginConfig{Name: name, Config: cfg}
	if i >= 0 {
		next[i] = p
	} else {
		next = append(next, p)
	}
	if _, err := plugin.NewManager(next, plugin.Options{}); err != nil {
		return adminapi.InvalidError("could not apply plugin configuration")
	}
	s.adminPlugins = next
	return nil
}
