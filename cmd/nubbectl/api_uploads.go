package main

import (
	"context"
	"fmt"

	"github.com/klppl/nubbe/adminapi"
)

func runAPIUploads(ctx context.Context, opts *apiOptions, command string, args []string) error {
	var (
		expected int
		usage    string
	)
	switch command {
	case "server uploads":
		expected, usage = 0, "usage: nubbectl api server uploads"
	case "user uploads":
		expected, usage = 1, "usage: nubbectl api user uploads <name>"
	case "user delete-upload":
		expected, usage = 2, "usage: nubbectl api user delete-upload <name> <upload-id>"
	}
	return opts.runSubCmd("nubbectl api "+command, usage, args, expected, expected, nil, func(client adminapi.Service, pos []string) error {
		var username string
		if len(pos) > 0 {
			username = pos[0]
		}
		if command == "user delete-upload" {
			if err := client.DeleteUpload(ctx, username, pos[1]); err != nil {
				return err
			}
			return formatActionResult(opts.stdout, opts.output, "Upload deleted.", map[string]bool{"deleted": true})
		}
		res, err := client.Uploads(ctx, username)
		if err != nil {
			return err
		}
		if opts.output == "json" {
			return writeIndentedJSON(opts.stdout, res)
		}
		for _, file := range res.Files {
			if _, err := fmt.Fprintf(opts.stdout, "%q %d bytes %s\n", file.ID, file.Bytes, file.URL); err != nil {
				return err
			}
		}
		if res.QuotaBytes > 0 {
			_, err = fmt.Fprintf(opts.stdout, "%d file(s), %d of %d bytes used.\n", res.Count, res.Bytes, res.QuotaBytes)
		} else {
			_, err = fmt.Fprintf(opts.stdout, "%d file(s), %d bytes used.\n", res.Count, res.Bytes)
		}
		return err
	})
}
