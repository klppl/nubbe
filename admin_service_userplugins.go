package nubbe

import (
	"context"

	"github.com/klppl/nubbe/adminapi"
)

// TODO: stubs from the shared contract; replaced by the userplugins implementation.

func (s *adminService) ListUserPlugins(ctx context.Context, username string, networkID int64) ([]adminapi.UserPlugin, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *adminService) SetUserPluginEnabled(ctx context.Context, username string, networkID int64, plugin string, enabled *bool) error {
	return adminapi.ErrNotImplemented
}

func (s *adminService) SetUserPluginSettings(ctx context.Context, username string, networkID int64, plugin string, values map[string]string) error {
	return adminapi.ErrNotImplemented
}
