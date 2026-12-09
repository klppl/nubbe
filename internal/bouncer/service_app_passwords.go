package bouncer

import (
	"fmt"
	"time"
)

func handleAppPasswordList(ctx *serviceContext, args []string) error {
	username, err := serviceAccountTarget(ctx, args)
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

func handleAppPasswordCreate(ctx *serviceContext, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("a device name is required")
	}
	username, err := serviceAccountTarget(ctx, args[1:])
	if err != nil {
		return err
	}
	created, err := ctx.adminService().CreateAppPassword(ctx, username, args[0])
	if err != nil {
		return err
	}
	ctx.print(fmt.Sprintf("Created app password %s for %q. Copy the following password now.", created.ID, created.Name))
	ctx.print("App-password " + created.Password)
	return nil
}

func handleAppPasswordRevoke(ctx *serviceContext, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("an app password ID is required")
	}
	username, err := serviceAccountTarget(ctx, args[1:])
	if err != nil {
		return err
	}
	if err := ctx.adminService().RevokeAppPassword(ctx, username, args[0]); err != nil {
		return err
	}
	ctx.print("App password revoked.")
	return nil
}
