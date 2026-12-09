package bouncer

import (
	"context"
	"slices"
	"strconv"

	"github.com/klppl/nubbe/adminapi"
)

// SetFileConfig applies reloadable file settings plus persisted overrides.
func (s *Server) SetFileConfig(ctx context.Context, cfg *Config) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	overrides, err := s.db.ListServerSettings(ctx)
	if err != nil {
		return err
	}
	for key, value := range overrides {
		normalized, err := adminapi.NormalizeServerSetting(key, value)
		if err != nil {
			s.Logger.Warn("ignoring invalid server setting override", "key", key)
			delete(overrides, key)
			continue
		}
		overrides[key] = normalized
	}
	cp := *cfg
	s.fileConfig = &cp
	s.settingsOverrides = overrides
	s.applyServerSettings()
	return nil
}

func (s *Server) applyServerSettings() {
	cfg := *s.fileConfig
	for key, value := range s.settingsOverrides {
		switch key {
		case "title":
			cfg.Title = value
		case "motd":
			cfg.MOTD = value
		case "max-user-networks":
			cfg.MaxUserNetworks, _ = strconv.Atoi(value)
		}
	}
	s.SetConfig(&cfg)
}

func (s *adminService) GetServerSettings(ctx context.Context) ([]adminapi.ServerSetting, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	srv := s.srv
	srv.settingsMu.Lock()
	defer srv.settingsMu.Unlock()
	cfg := srv.Config()
	out := []adminapi.ServerSetting{
		{Key: "title", Value: cfg.Title},
		{Key: "motd", Value: cfg.MOTD},
		{Key: "max-user-networks", Value: strconv.Itoa(cfg.MaxUserNetworks)},
	}
	for i := range out {
		out[i].Source = "config"
		if _, ok := srv.settingsOverrides[out[i].Key]; ok {
			out[i].Source = "override"
		}
	}
	return out, nil
}

func (s *adminService) UpdateServerSetting(ctx context.Context, key, value string) error {
	value, err := adminapi.NormalizeServerSetting(key, value)
	if err != nil {
		return err
	}
	return s.changeServerSetting(ctx, key, &value)
}

func (s *adminService) ResetServerSetting(ctx context.Context, key string) error {
	if !slices.Contains(adminapi.ServerSettingKeys(), key) {
		return adminapi.ErrNotFound
	}
	return s.changeServerSetting(ctx, key, nil)
}

func (s *adminService) changeServerSetting(ctx context.Context, key string, value *string) (auditErr error) {
	defer func() { s.recordAudit(ctx, "server.setting.update", key, auditErr) }()
	srv := s.srv
	srv.settingsMu.Lock()
	defer srv.settingsMu.Unlock()
	if srv.fileConfig == nil {
		cp := *srv.Config()
		srv.fileConfig = &cp
		srv.settingsOverrides = make(map[string]string)
	}
	if value == nil {
		if err := srv.db.DeleteServerSetting(ctx, key); err != nil {
			return err
		}
		delete(srv.settingsOverrides, key)
	} else {
		if err := srv.db.StoreServerSetting(ctx, key, *value); err != nil {
			return err
		}
		srv.settingsOverrides[key] = *value
	}
	srv.applyServerSettings()
	return nil
}
