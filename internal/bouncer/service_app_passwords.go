package bouncer

import (
	"fmt"
	"time"
)

func handleServiceAppPasswordList(ctx *serviceContext, params []string) error {
	username, err := serviceAccountTarget(ctx, params)
	if err != nil {
		return err
	}
	devices, err := ctx.adminService().ListAppPasswords(ctx, username)
	if err != nil {
		return err
	}
	for _, device := range devices {
		ctx.print(fmt.Sprintf("%s %q %s", device.ID, device.Name, device.CreatedAt.UTC().Format(time.RFC3339)))
	}
	if len(devices) == 0 {
		ctx.print("No app passwords.")
	}
	return nil
}

func handleServiceAppPasswordCreate(ctx *serviceContext, params []string) error {
	if len(params) == 0 {
		return fmt.Errorf("a device name is required")
	}
	username, err := serviceAccountTarget(ctx, params[1:])
	if err != nil {
		return err
	}
	created, err := ctx.adminService().CreateAppPassword(ctx, username, params[0])
	if err != nil {
		return err
	}
	ctx.print(fmt.Sprintf("Created app password %s for %q. Copy the following password now.", created.ID, created.Name))
	ctx.print("App-password " + created.Password)
	return nil
}

func handleServiceAppPasswordRevoke(ctx *serviceContext, params []string) error {
	if len(params) == 0 {
		return fmt.Errorf("an app password ID is required")
	}
	username, err := serviceAccountTarget(ctx, params[1:])
	if err != nil {
		return err
	}
	if err := ctx.adminService().RevokeAppPassword(ctx, username, params[0]); err != nil {
		return err
	}
	ctx.print("App password revoked.")
	return nil
}
