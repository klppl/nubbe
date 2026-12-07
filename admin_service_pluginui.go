package nubbe

import (
	"context"

	"github.com/klppl/nubbe/adminapi"
)

// TODO: stubs from the shared contract; replaced by the pluginui implementation.

func (s *adminService) GetPluginUI(ctx context.Context, username string, networkID int64, plugin string) (*adminapi.PluginUI, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *adminService) RunPluginAction(ctx context.Context, username string, networkID int64, plugin, action string, values map[string]string) (string, error) {
	return "", adminapi.ErrNotImplemented
}
