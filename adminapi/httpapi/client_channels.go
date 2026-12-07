package httpapi

import (
	"context"

	"github.com/klppl/nubbe/adminapi"
)

// TODO: stubs from the shared contract; replaced by the channels implementation.

func (c *Client) ListChannels(ctx context.Context, username string, networkID int64) ([]adminapi.ChannelStatus, error) {
	return nil, adminapi.ErrNotImplemented
}

func (c *Client) GetChannel(ctx context.Context, username string, networkID int64, name string) (*adminapi.ChannelStatus, error) {
	return nil, adminapi.ErrNotImplemented
}

func (c *Client) CreateChannel(ctx context.Context, username string, networkID int64, name string, p adminapi.ChannelParams) error {
	return adminapi.ErrNotImplemented
}

func (c *Client) UpdateChannel(ctx context.Context, username string, networkID int64, name string, p adminapi.ChannelParams) error {
	return adminapi.ErrNotImplemented
}

func (c *Client) DeleteChannel(ctx context.Context, username string, networkID int64, name string) error {
	return adminapi.ErrNotImplemented
}
