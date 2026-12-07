package httpapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/klppl/nubbe/adminapi"
)

func (c *Client) ListServerPlugins(ctx context.Context) ([]adminapi.ServerPlugin, error) {
	var out []adminapi.ServerPlugin
	err := c.do(ctx, http.MethodGet, "/v1/server/plugins/catalog", nil, &out)
	return out, err
}

func (c *Client) LoadServerPlugin(ctx context.Context, name string, cfg map[string][]string) error {
	return c.do(ctx, http.MethodPost, "/v1/server/plugins", serverPluginLoadRequest{Name: name, Config: cfg}, nil)
}

func (c *Client) UpdateServerPluginConfig(ctx context.Context, name string, cfg map[string][]string) error {
	if cfg == nil {
		cfg = make(map[string][]string)
	}
	return c.do(ctx, http.MethodPut, "/v1/server/plugins/"+url.PathEscape(name), cfg, nil)
}

func (c *Client) UnloadServerPlugin(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/v1/server/plugins/"+url.PathEscape(name), nil, nil)
}
