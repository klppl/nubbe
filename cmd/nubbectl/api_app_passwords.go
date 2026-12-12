package main

import (
	"context"
	"fmt"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

func runAPIAppPasswords(ctx context.Context, opts *apiOptions, command string, args []string) error {
	expected, usage := 1, "usage: nubbectl api user app-passwords <name>"
	switch command {
	case "create-app-password":
		expected, usage = 2, "usage: nubbectl api user create-app-password <name> <device-name>"
	case "revoke-app-password":
		expected, usage = 2, "usage: nubbectl api user revoke-app-password <name> <id>"
	}
	return opts.runSubCmd("nubbectl api user "+command, usage, args, expected, expected, nil, func(client adminapi.Service, pos []string) error {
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
	})
}
