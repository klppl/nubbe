package nubbe

import (
	"context"

	"github.com/klppl/nubbe/adminapi"
)

// TODO: stubs from the shared contract; replaced by the channels implementation.

func (s *adminService) ListChannels(ctx context.Context, username string, networkID int64) ([]adminapi.ChannelStatus, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *adminService) GetChannel(ctx context.Context, username string, networkID int64, name string) (*adminapi.ChannelStatus, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *adminService) CreateChannel(ctx context.Context, username string, networkID int64, name string, p adminapi.ChannelParams) error {
	return adminapi.ErrNotImplemented
}

func (s *adminService) UpdateChannel(ctx context.Context, username string, networkID int64, name string, p adminapi.ChannelParams) error {
	return adminapi.ErrNotImplemented
}

func (s *adminService) DeleteChannel(ctx context.Context, username string, networkID int64, name string) error {
	return adminapi.ErrNotImplemented
}
