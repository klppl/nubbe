package httpapi

import (
	"context"

	"github.com/klppl/nubbe/adminapi"
)

// TODO: stubs from the shared contract; replaced by the ops implementation.

func (c *Client) ServerInfo(ctx context.Context) (*adminapi.ServerInfo, error) {
	return nil, adminapi.ErrNotImplemented
}

func (c *Client) ListPlugins(ctx context.Context) ([]adminapi.PluginInfo, error) {
	return nil, adminapi.ErrNotImplemented
}

func (c *Client) Traffic(ctx context.Context, username string) ([]adminapi.TrafficStats, error) {
	return nil, adminapi.ErrNotImplemented
}

func (c *Client) Broadcast(ctx context.Context, text string) error {
	return adminapi.ErrNotImplemented
}
