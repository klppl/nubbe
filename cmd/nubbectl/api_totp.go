package main

import (
	"context"

	"github.com/klppl/nubbe/adminapi"
)

func runAPIResetTOTP(ctx context.Context, opts *apiOptions, args []string) error {
	return opts.runSubCmd("nubbectl api user reset-totp", "usage: nubbectl api user reset-totp <name>", args, 1, 1, nil, func(client adminapi.Service, pos []string) error {
		if err := client.ResetBrowserTOTP(ctx, pos[0]); err != nil {
			return err
		}
		return formatActionResult(opts.stdout, opts.output, "Web admin two-factor authentication reset.", map[string]bool{"reset": true})
	})
}
