package memory

import (
	"context"
	"slices"
	"strconv"

	"github.com/klppl/nubbe/adminapi"
)

func (s *Service) GetServerSettings(ctx context.Context) ([]adminapi.ServerSetting, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	info := s.baseServerInfo()
	out := []adminapi.ServerSetting{
		{Key: "title", Value: info.Title},
		{Key: "motd", Value: info.MOTD},
		{Key: "max-user-networks", Value: strconv.Itoa(info.MaxUserNetworks)},
	}
	for i := range out {
		out[i].Source = "config"
		if value, ok := s.settingsOverrides[out[i].Key]; ok {
			out[i].Value, out[i].Source = value, "override"
		}
	}
	return out, nil
}

func (s *Service) UpdateServerSetting(ctx context.Context, key, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	value, err := adminapi.NormalizeServerSetting(key, value)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settingsOverrides == nil {
		s.settingsOverrides = make(map[string]string)
	}
	s.settingsOverrides[key] = value
	return nil
}

func (s *Service) ResetServerSetting(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !slices.Contains(adminapi.ServerSettingKeys(), key) {
		return adminapi.ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.settingsOverrides, key)
	return nil
}
