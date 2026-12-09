package main

import (
	"context"
	"fmt"
	"time"
)

func runAPIAppPasswords(ctx context.Context, opts *apiOptions, command string, args []string) error {
	fs := newSubFlagSet("nubbectl api user "+command, opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	expected := 1
	if command != "app-passwords" {
		expected = 2
	}
	if len(pos) != expected {
		switch command {
		case "create-app-password":
			return fmt.Errorf("usage: nubbectl api user create-app-password <name> <device-name>")
		case "revoke-app-password":
			return fmt.Errorf("usage: nubbectl api user revoke-app-password <name> <id>")
		default:
			return fmt.Errorf("usage: nubbectl api user app-passwords <name>")
		}
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()
	switch command {
	case "create-app-password":
		item, err := client.CreateAppPassword(ctx, pos[0], pos[1])
		if err != nil {
			return err
		}
		if opts.output == "json" {
			return writeIndentedJSON(opts.stdout, item)
		}
		_, err = fmt.Fprintln(opts.stdout, item.Password)
		return err
	case "revoke-app-password":
		if err := client.RevokeAppPassword(ctx, pos[0], pos[1]); err != nil {
			return err
		}
		return formatActionResult(opts.stdout, opts.output, "App password revoked.", map[string]bool{"revoked": true})
	default:
		items, err := client.ListAppPasswords(ctx, pos[0])
		if err != nil {
			return err
		}
		if opts.output == "json" {
			return writeIndentedJSON(opts.stdout, items)
		}
		for _, item := range items {
			if _, err := fmt.Fprintf(opts.stdout, "%s %q %s\n", item.ID, item.Name, item.CreatedAt.UTC().Format(time.RFC3339)); err != nil {
				return err
			}
		}
		return nil
	}
}
