package memory

import (
	"context"

	"github.com/klppl/nubbe/adminapi"
)

// TODO: stubs from the shared contract; replaced by the channels implementation.

func (s *Service) ListChannels(ctx context.Context, username string, networkID int64) ([]adminapi.ChannelStatus, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *Service) GetChannel(ctx context.Context, username string, networkID int64, name string) (*adminapi.ChannelStatus, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *Service) CreateChannel(ctx context.Context, username string, networkID int64, name string, p adminapi.ChannelParams) error {
	return adminapi.ErrNotImplemented
}

func (s *Service) UpdateChannel(ctx context.Context, username string, networkID int64, name string, p adminapi.ChannelParams) error {
	return adminapi.ErrNotImplemented
}

func (s *Service) DeleteChannel(ctx context.Context, username string, networkID int64, name string) error {
	return adminapi.ErrNotImplemented
}
