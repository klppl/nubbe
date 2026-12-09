package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// runAPITraffic streams a user's redacted IRC traffic until interrupted.
func runAPITraffic(ctx context.Context, opts *apiOptions, args []string) error {
	var networkID int64
	fs := newSubFlagSet("nubbectl api traffic", opts.stderr)
	opts.addCommonFlags(fs)
	fs.Int64Var(&networkID, "network", 0, "only this network ID")
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("usage: nubbectl api traffic <user> [-network ID]")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()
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
}
