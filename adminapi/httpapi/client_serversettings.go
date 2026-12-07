package httpapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/klppl/nubbe/adminapi"
)

func (c *Client) GetServerSettings(ctx context.Context) ([]adminapi.ServerSetting, error) {
	var out []adminapi.ServerSetting
	err := c.do(ctx, http.MethodGet, "/v1/server/settings", nil, &out)
	return out, err
}

func (c *Client) UpdateServerSetting(ctx context.Context, key, value string) error {
	return c.do(ctx, http.MethodPut, "/v1/server/settings/"+url.PathEscape(key), serverSettingRequest{Value: &value}, nil)
}

func (c *Client) ResetServerSetting(ctx context.Context, key string) error {
	return c.do(ctx, http.MethodDelete, "/v1/server/settings/"+url.PathEscape(key), nil, nil)
}
