package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/klppl/nubbe/adminapi"
)

// pluginUIPath builds a pluginui route; username "" is the server scope.
func pluginUIPath(username string, networkID int64, plugin string, rest ...string) string {
	if username != "" {
		rest = append([]string{plugin}, rest...)
		return userPluginsPath(username, networkID, rest...)
	}
	p := "/v1/plugins/" + url.PathEscape(plugin)
	for _, s := range rest {
		p += "/" + url.PathEscape(s)
	}
	if networkID != 0 {
		p += "?network=" + strconv.FormatInt(networkID, 10)
	}
	return p
}

func (c *Client) GetPluginUI(ctx context.Context, username string, networkID int64, plugin string) (*adminapi.PluginUI, error) {
	var dto PluginUI
	if err := c.do(ctx, http.MethodGet, pluginUIPath(username, networkID, plugin, "ui"), nil, &dto); err != nil {
		return nil, err
	}
	ui := dto.toAPI()
	return &ui, nil
}

func (c *Client) RunPluginAction(ctx context.Context, username string, networkID int64, plugin, action string, values map[string]string) (string, error) {
	if values == nil {
		values = map[string]string{}
	}
	var res PluginActionResult
	if err := c.do(ctx, http.MethodPost, pluginUIPath(username, networkID, plugin, "actions", action), values, &res); err != nil {
		return "", err
	}
	return res.Message, nil
}
