package main

import (
	"context"
	"fmt"
)

func runAPIUploads(ctx context.Context, opts *apiOptions, command string, args []string) error {
	fs := newSubFlagSet("nubbectl api "+command, opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	var username string
	switch command {
	case "server uploads":
		if len(pos) != 0 {
			return fmt.Errorf("usage: nubbectl api server uploads")
		}
	case "user uploads":
		if len(pos) != 1 {
			return fmt.Errorf("usage: nubbectl api user uploads <name>")
		}
		username = pos[0]
	case "user delete-upload":
		if len(pos) != 2 {
			return fmt.Errorf("usage: nubbectl api user delete-upload <name> <upload-id>")
		}
		username = pos[0]
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()
	if command == "user delete-upload" {
		if err := client.DeleteUpload(ctx, username, pos[1]); err != nil {
			return err
		}
		return formatActionResult(opts.stdout, opts.output, "Upload deleted.", map[string]bool{"deleted": true})
	}
	usage, err := client.Uploads(ctx, username)
	if err != nil {
		return err
	}
	if opts.output == "json" {
		return writeIndentedJSON(opts.stdout, usage)
	}
	for _, file := range usage.Files {
		if _, err := fmt.Fprintf(opts.stdout, "%q %d bytes %s\n", file.ID, file.Bytes, file.URL); err != nil {
			return err
		}
	}
	if usage.QuotaBytes > 0 {
		_, err = fmt.Fprintf(opts.stdout, "%d file(s), %d of %d bytes used.\n", usage.Count, usage.Bytes, usage.QuotaBytes)
	} else {
		_, err = fmt.Fprintf(opts.stdout, "%d file(s), %d bytes used.\n", usage.Count, usage.Bytes)
	}
	return err
}
