package main

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

const historyUsage = `usage: nubbectl api history targets <user> <network-id>
       nubbectl api history show <user> <network-id> <target> [-before RFC3339] [-cursor C] [-limit N]
       nubbectl api history search <user> <network-id> [-in target] [-from nick] [-cursor C] [-limit N] <text...>
       nubbectl api history export <user> <network-id> <target> [-format text|json] [-limit N]`

func runAPIHistory(ctx context.Context, opts *apiOptions, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", historyUsage)
	}
	command := args[0]
	var (
		before, in, from, format, cursor string
		limit                            int
	)
	fs := newSubFlagSet("nubbectl api history "+command, opts.stderr)
	opts.addCommonFlags(fs)
	switch command {
	case "targets":
	case "show":
		fs.StringVar(&before, "before", "", "show messages before this RFC 3339 time")
		fs.IntVar(&limit, "limit", 0, "number of messages (default 100)")
		fs.StringVar(&cursor, "cursor", "", "show the page before this cursor (printed after a full page)")
	case "search":
		fs.StringVar(&in, "in", "", "search one channel or nick")
		fs.StringVar(&from, "from", "", "only messages from this nick")
		fs.IntVar(&limit, "limit", 0, "number of matches (default 100)")
		fs.StringVar(&cursor, "cursor", "", "show the matches before this cursor (printed after a full page)")
	case "export":
		fs.StringVar(&format, "format", "text", "text or json")
		fs.IntVar(&limit, "limit", 0, fmt.Sprintf("newest messages to export (default and maximum %d)", adminapi.MaxHistoryExport))
	default:
		return fmt.Errorf("unknown history subcommand %q (expected targets, show, search or export)\n%s", command, historyUsage)
	}
	pos, err := parseMixedArgs(fs, args[1:])
	if err != nil {
		return err
	}
	if len(pos) < 2 || (command == "targets" && len(pos) != 2) || ((command == "show" || command == "export") && len(pos) != 3) || (command == "search" && len(pos) < 3 && from == "") {
		return fmt.Errorf("%s", historyUsage)
	}
	username := pos[0]
	netID, err := strconv.ParseInt(pos[1], 10, 64)
	if err != nil {
		return fmt.Errorf("invalid network ID %q", pos[1])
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
	case "targets":
		targets, err := client.ListHistoryTargets(ctx, username, netID)
		if err != nil {
			return err
		}
		if opts.output == "json" {
			return writeIndentedJSON(opts.stdout, targets)
		}
		for _, t := range targets {
			if _, err := fmt.Fprintf(opts.stdout, "%s\t%s\n", t.Name, t.LatestMessage.UTC().Format(time.RFC3339)); err != nil {
				return err
			}
		}
		return nil
	case "export":
		_, err := adminapi.ExportHistory(ctx, client, username, netID, adminapi.HistoryQuery{Target: pos[2]}, format, limit, opts.stdout)
		return err
	}

	q := adminapi.HistoryQuery{Limit: limit, Cursor: cursor}
	if command == "show" {
		q.Target = pos[2]
		if before != "" {
			if q.Before, err = time.Parse(time.RFC3339Nano, before); err != nil {
				return fmt.Errorf("invalid -before time %q (want RFC 3339)", before)
			}
		}
	} else {
		q.Target, q.From, q.Text = in, from, strings.Join(pos[2:], " ")
	}
	msgs, err := client.QueryHistory(ctx, username, netID, q)
	if err != nil {
		return err
	}
	if opts.output == "json" {
		if msgs == nil {
			msgs = []adminapi.HistoryMessage{}
		}
		return writeIndentedJSON(opts.stdout, msgs)
	}
	for _, msg := range msgs {
		if _, err := fmt.Fprintln(opts.stdout, adminapi.FormatHistoryLine(msg, q.Target == "")); err != nil {
			return err
		}
	}
	if pageSize := max(limit, 0); len(msgs) > 0 && msgs[0].Cursor != "" && len(msgs) == cmp.Or(pageSize, adminapi.DefaultHistoryLimit) {
		fmt.Fprintf(opts.stderr, "older messages: -cursor %s\n", msgs[0].Cursor)
	}
	return nil
}
