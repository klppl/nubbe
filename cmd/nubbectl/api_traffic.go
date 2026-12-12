package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

// runAPITraffic streams a user's redacted IRC traffic until interrupted.
func runAPITraffic(ctx context.Context, opts *apiOptions, args []string) error {
	var networkID int64
	return opts.runSubCmd("nubbectl api traffic", "usage: nubbectl api traffic <user> [-network ID]", args, 1, 1, func(fs *flag.FlagSet) {
		fs.Int64Var(&networkID, "network", 0, "only this network ID")
	}, func(client adminapi.Service, pos []string) error {
		lines, err := client.InspectTraffic(ctx, pos[0], networkID)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(opts.stdout)
		for l := range lines {
			if opts.output == "json" {
				err = enc.Encode(l)
			} else {
				if l.Dropped > 0 {
					fmt.Fprintf(opts.stdout, "... %d line(s) dropped\n", l.Dropped)
				}
				peer := "server"
				if l.Side == "downstream" {
					peer = fmt.Sprintf("client %d", l.Conn)
				}
				where := peer + " -> nubbe"
				if l.Dir == "out" {
					where = "nubbe -> " + peer
				}
				_, err = fmt.Fprintf(opts.stdout, "%s net=%d %s %s\n", l.Time.UTC().Format(time.TimeOnly), l.NetworkID, where, l.Line)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}
