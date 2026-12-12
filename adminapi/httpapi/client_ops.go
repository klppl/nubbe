package httpapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/klppl/nubbe/adminapi"
)

func (c *Client) ServerInfo(ctx context.Context) (*adminapi.ServerInfo, error) {
	var dto ServerInfo
	if err := c.do(ctx, http.MethodGet, "/v1/server/info", nil, &dto); err != nil {
		return nil, err
	}
	info := dto.toAPI()
	return &info, nil
}

func (c *Client) ListPlugins(ctx context.Context) ([]adminapi.PluginInfo, error) {
	var dtos []PluginInfo
	if err := c.do(ctx, http.MethodGet, "/v1/server/plugins", nil, &dtos); err != nil {
		return nil, err
	}
	out := make([]adminapi.PluginInfo, len(dtos))
	for i, d := range dtos {
		out[i] = d.toAPI()
	}
	return out, nil
}

func (c *Client) Traffic(ctx context.Context, username string) ([]adminapi.TrafficStats, error) {
	path := "/v1/server/traffic"
	if username != "" {
		q := url.Values{}
		q.Set("username", username)
		path += "?" + q.Encode()
	}
	var dtos []TrafficStats
	if err := c.do(ctx, http.MethodGet, path, nil, &dtos); err != nil {
		return nil, err
	}
	out := make([]adminapi.TrafficStats, len(dtos))
	for i, d := range dtos {
		out[i] = d.toAPI()
	}
	return out, nil
}

func (c *Client) Broadcast(ctx context.Context, text string) error {
	return c.do(ctx, http.MethodPost, "/v1/server/broadcast", BroadcastRequest{Text: text}, nil)
}
