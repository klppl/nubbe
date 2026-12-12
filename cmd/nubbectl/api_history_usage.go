package main

import (
	"context"
	"flag"
	"fmt"

	"github.com/klppl/nubbe/adminapi"
)

func runAPIHistoryUsage(ctx context.Context, opts *apiOptions, scoped bool, args []string) error {
	var expiry string
	expected, usage := 0, "usage: nubbectl api server history-usage [-expiry duration]"
	if scoped {
		expected, usage = 1, "usage: nubbectl api user history-usage <name> [-expiry duration]"
	}
	return opts.runSubCmd("nubbectl api history-usage", usage, args, expected, expected, func(fs *flag.FlagSet) {
		fs.StringVar(&expiry, "expiry", "", "preview a proposed history retention duration (0 disables expiry)")
	}, func(client adminapi.Service, pos []string) error {
		var username string
		if scoped {
			username = pos[0]
		}
		res, err := client.HistoryUsage(ctx, username, expiry)
		if err != nil {
			return err
		}
		if opts.output == "json" {
			return writeIndentedJSON(opts.stdout, res)
		}
		for _, row := range res.Networks {
			if _, err := fmt.Fprintf(opts.stdout, "%q / %q: %d messages, %d bytes; would delete %d messages, %d bytes\n", row.Username, row.Network, row.Messages, row.Bytes, row.ExpiredMessages, row.ExpiredBytes); err != nil {
				return err
			}
		}
		if res.Cutoff != nil {
			if _, err := fmt.Fprintf(opts.stdout, "Cutoff: %s\n", res.Cutoff.Format("2006-01-02 15:04:05 MST")); err != nil {
				return err
			}
		}
		_, err = fmt.Fprintf(opts.stdout, "Total: %d messages, %d bytes; would delete %d messages, %d bytes\n", res.Totals.Messages, res.Totals.Bytes, res.Totals.ExpiredMessages, res.Totals.ExpiredBytes)
		return err
	})
}
