package httpapi

import (
	"context"
	"net/http"

	"github.com/klppl/nubbe/adminapi"
)

func (c *Client) EditConnectCommands(ctx context.Context, username string, networkID int64, edit adminapi.ConnectCommandEdit) ([]string, error) {
	req := ConnectCommandEditRequest{
		Action:   edit.Action,
		Command:  edit.Command,
		Index:    edit.Index,
		ToIndex:  edit.ToIndex,
		Commands: edit.Commands,
	}
	var resp ConnectCommandsResponse
	if err := c.do(ctx, http.MethodPost, networkAuthPath(username, networkID, "connect-commands"), req, &resp); err != nil {
		return nil, err
	}
	return resp.ConnectCommandsRedacted, nil
}
