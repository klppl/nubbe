package main

import (
	"context"
	"flag"
	"fmt"

	"github.com/klppl/nubbe/adminapi"
)

func runAPIAudit(ctx context.Context, opts *apiOptions, args []string) error {
	var limit int
	if _, err := opts.parseSubCmd("nubbectl api server audit", "usage: nubbectl api server audit [-limit n]", args, 0, 0, func(fs *flag.FlagSet) {
		fs.IntVar(&limit, "limit", adminapi.DefaultAuditLimit, "maximum audit entries")
	}); err != nil {
		return err
	}
	if limit < 1 || limit > adminapi.MaxAuditLimit {
		return fmt.Errorf("audit limit must be between 1 and %d", adminapi.MaxAuditLimit)
	}
	return opts.withClient(func(client adminapi.Service) error {
		entries, err := client.ListAudit(ctx, limit)
		if err != nil {
			return err
		}
		if opts.output == "json" {
			return writeIndentedJSON(opts.stdout, entries)
		}
		for _, entry := range entries {
			if _, err := fmt.Fprintf(opts.stdout, "%s %s:%q %s %q %s\n", entry.Time.UTC().Format("2006-01-02T15:04:05Z"), entry.Surface, entry.Actor, entry.Action, entry.Target, entry.Outcome); err != nil {
				return err
			}
		}
		return nil
	})
}
