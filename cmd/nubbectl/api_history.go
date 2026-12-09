package main

import (
	"context"
	"fmt"
)

func runAPIHistoryUsage(ctx context.Context, opts *apiOptions, scoped bool, args []string) error {
	fs := newSubFlagSet("nubbectl api history-usage", opts.stderr)
	opts.addCommonFlags(fs)
	expiry := fs.String("expiry", "", "preview a proposed history retention duration (0 disables expiry)")
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	var username string
	if scoped {
		if len(pos) != 1 {
			return fmt.Errorf("usage: nubbectl api user history-usage <name> [-expiry duration]")
		}
		username = pos[0]
	} else if len(pos) != 0 {
		return fmt.Errorf("usage: nubbectl api server history-usage [-expiry duration]")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()
	usage, err := client.HistoryUsage(ctx, username, *expiry)
	if err != nil {
		return err
	}
	if opts.output == "json" {
		return writeIndentedJSON(opts.stdout, usage)
	}
	for _, row := range usage.Networks {
		if _, err := fmt.Fprintf(opts.stdout, "%q / %q: %d messages, %d bytes; would delete %d messages, %d bytes\n", row.Username, row.Network, row.Messages, row.Bytes, row.ExpiredMessages, row.ExpiredBytes); err != nil {
			return err
		}
	}
	if usage.Cutoff != nil {
		if _, err := fmt.Fprintf(opts.stdout, "Cutoff: %s\n", usage.Cutoff.Format("2006-01-02 15:04:05 MST")); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(opts.stdout, "Total: %d messages, %d bytes; would delete %d messages, %d bytes\n", usage.Totals.Messages, usage.Totals.Bytes, usage.Totals.ExpiredMessages, usage.Totals.ExpiredBytes)
	return err
}
