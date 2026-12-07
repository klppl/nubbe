package memory

import (
	"context"

	"github.com/klppl/nubbe/adminapi"
)

// TODO: stubs from the shared contract; replaced by the ops implementation.

func (s *Service) ServerInfo(ctx context.Context) (*adminapi.ServerInfo, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *Service) ListPlugins(ctx context.Context) ([]adminapi.PluginInfo, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *Service) Traffic(ctx context.Context, username string) ([]adminapi.TrafficStats, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *Service) Broadcast(ctx context.Context, text string) error {
	return adminapi.ErrNotImplemented
}
