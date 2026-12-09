package main

import (
	"context"
	"fmt"
)

func runAPIResetTOTP(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api user reset-totp", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("usage: nubbectl api user reset-totp <name>")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()
	if err := client.ResetBrowserTOTP(ctx, pos[0]); err != nil {
		return err
	}
	return formatActionResult(opts.stdout, opts.output, "Web admin two-factor authentication reset.", map[string]bool{"reset": true})
}
