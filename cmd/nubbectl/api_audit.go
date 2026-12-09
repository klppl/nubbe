package main

import (
	"context"
	"fmt"

	"github.com/klppl/nubbe/adminapi"
)

func runAPIAudit(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api server audit", opts.stderr)
	opts.addCommonFlags(fs)
	limit := fs.Int("limit", adminapi.DefaultAuditLimit, "maximum audit entries")
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return fmt.Errorf("usage: nubbectl api server audit [-limit n]")
	}
	if *limit < 1 || *limit > adminapi.MaxAuditLimit {
		return fmt.Errorf("audit limit must be between 1 and %d", adminapi.MaxAuditLimit)
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()
	entries, err := client.ListAudit(ctx, *limit)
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
}
