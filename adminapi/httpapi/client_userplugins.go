package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/klppl/nubbe/adminapi"
)

func userPluginsPath(username string, networkID int64, rest ...string) string {
	p := "/v1/users/" + url.PathEscape(username) + "/plugins"
	for _, s := range rest {
		p += "/" + url.PathEscape(s)
	}
	if networkID != 0 {
		p += "?network=" + strconv.FormatInt(networkID, 10)
	}
	return p
}

func (c *Client) ListUserPlugins(ctx context.Context, username string, networkID int64) ([]adminapi.UserPlugin, error) {
	var dtos []UserPlugin
	if err := c.do(ctx, http.MethodGet, userPluginsPath(username, networkID), nil, &dtos); err != nil {
		return nil, err
	}
	out := make([]adminapi.UserPlugin, len(dtos))
	for i, d := range dtos {
		out[i] = d.toAPI()
	}
	return out, nil
}

func (c *Client) SetUserPluginEnabled(ctx context.Context, username string, networkID int64, plugin string, enabled *bool) error {
	req := SetUserPluginEnabledRequest{Enabled: NullableBool{Set: true, Value: enabled}}
	return c.do(ctx, http.MethodPut, userPluginsPath(username, networkID, plugin, "enabled"), req, nil)
}

func (c *Client) SetUserPluginSettings(ctx context.Context, username string, networkID int64, plugin string, values map[string]string) error {
	if values == nil {
		values = map[string]string{}
	}
	return c.do(ctx, http.MethodPatch, userPluginsPath(username, networkID, plugin, "settings"), values, nil)
}
