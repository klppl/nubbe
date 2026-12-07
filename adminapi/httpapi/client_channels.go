package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/klppl/nubbe/adminapi"
)

func channelsPath(username string, networkID int64) string {
	return fmt.Sprintf("/v1/users/%s/networks/%d/channels", url.PathEscape(username), networkID)
}

func channelPath(username string, networkID int64, name string) string {
	return channelsPath(username, networkID) + "/" + url.PathEscape(name)
}

// ListChannels lists the saved channels of a network. Channel keys are not
// disclosed by the API: a set key is reported as RedactedKey.
func (c *Client) ListChannels(ctx context.Context, username string, networkID int64) ([]adminapi.ChannelStatus, error) {
	var dtos []ChannelStatus
	if err := c.do(ctx, http.MethodGet, channelsPath(username, networkID), nil, &dtos); err != nil {
		return nil, err
	}
	out := make([]adminapi.ChannelStatus, len(dtos))
	for i, d := range dtos {
		out[i] = d.toAPI()
	}
	return out, nil
}

// GetChannel returns a saved channel. A set key is reported as RedactedKey.
func (c *Client) GetChannel(ctx context.Context, username string, networkID int64, name string) (*adminapi.ChannelStatus, error) {
	var dto ChannelStatus
	if err := c.do(ctx, http.MethodGet, channelPath(username, networkID, name), nil, &dto); err != nil {
		return nil, err
	}
	ch := dto.toAPI()
	return &ch, nil
}

func (c *Client) CreateChannel(ctx context.Context, username string, networkID int64, name string, p adminapi.ChannelParams) error {
	req := CreateChannelRequest{Name: name, ChannelParams: fromChannelParams(p)}
	return c.do(ctx, http.MethodPost, channelsPath(username, networkID), req, nil)
}

func (c *Client) UpdateChannel(ctx context.Context, username string, networkID int64, name string, p adminapi.ChannelParams) error {
	return c.do(ctx, http.MethodPatch, channelPath(username, networkID, name), fromChannelParams(p), nil)
}

func (c *Client) DeleteChannel(ctx context.Context, username string, networkID int64, name string) error {
	return c.do(ctx, http.MethodDelete, channelPath(username, networkID, name), nil, nil)
}
