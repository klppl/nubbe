package main

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/klppl/nubbe/adminapi"
)

func runAPINetworkPerform(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api network perform", opts.stderr)
	opts.addCommonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return fmt.Errorf("usage: nubbectl api network perform <list|add|remove|move|clear> ...")
	}
	switch rest[0] {
	case "list":
		return runAPINetworkPerformList(ctx, opts, rest[1:])
	case "add":
		return runAPINetworkPerformAdd(ctx, opts, rest[1:])
	case "remove":
		return runAPINetworkPerformRemove(ctx, opts, rest[1:])
	case "move":
		return runAPINetworkPerformMove(ctx, opts, rest[1:])
	case "clear":
		return runAPINetworkPerformClear(ctx, opts, rest[1:])
	default:
		return fmt.Errorf("unknown perform subcommand %q (expected list, add, remove, move or clear)", rest[0])
	}
}

func formatPerformList(w io.Writer, format string, cmds []string) error {
	if format == "json" {
		if cmds == nil {
			cmds = []string{}
		}
		return writeIndentedJSON(w, cmds)
	}
	if len(cmds) == 0 {
		fmt.Fprintln(w, "No perform commands configured.")
		return nil
	}
	for i, cmd := range cmds {
		fmt.Fprintf(w, "%d. %s\n", i+1, cmd)
	}
	return nil
}

func runAPINetworkPerformList(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api network perform list", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return fmt.Errorf("usage: nubbectl api network perform list <user> <network-id>")
	}
	id, err := strconv.ParseInt(pos[1], 10, 64)
	if err != nil {
		return fmt.Errorf("invalid network id %q", pos[1])
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	net, err := client.GetNetwork(ctx, pos[0], id)
	if err != nil {
		return err
	}
	return formatPerformList(opts.stdout, opts.output, net.ConnectCommandsRedacted)
}

func runAPINetworkPerformAdd(ctx context.Context, opts *apiOptions, args []string) error {
	var index int
	fs := newSubFlagSet("nubbectl api network perform add", opts.stderr)
	opts.addCommonFlags(fs)
	fs.IntVar(&index, "index", 0, "1-based insert position (default: append)")
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 3 {
		return fmt.Errorf("usage: nubbectl api network perform add <user> <network-id> [-index N] <command>")
	}
	id, err := strconv.ParseInt(pos[1], 10, 64)
	if err != nil {
		return fmt.Errorf("invalid network id %q", pos[1])
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	edit := adminapi.ConnectCommandEdit{
		Action:  adminapi.ConnectCommandAdd,
		Command: strings.Join(pos[2:], " "),
	}
	if index != 0 {
		if index < 1 {
			return fmt.Errorf("-index must be >= 1")
		}
		zero := index - 1
		edit.Index = &zero
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	redacted, err := client.EditConnectCommands(ctx, pos[0], id, edit)
	if err != nil {
		return err
	}
	return formatPerformList(opts.stdout, opts.output, redacted)
}

func runAPINetworkPerformRemove(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api network perform remove", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 3 {
		return fmt.Errorf("usage: nubbectl api network perform remove <user> <network-id> <N>")
	}
	id, err := strconv.ParseInt(pos[1], 10, 64)
	if err != nil {
		return fmt.Errorf("invalid network id %q", pos[1])
	}
	n, err := strconv.Atoi(pos[2])
	if err != nil || n < 1 {
		return fmt.Errorf("invalid index %q (expected 1-based number)", pos[2])
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	zero := n - 1
	redacted, err := client.EditConnectCommands(ctx, pos[0], id, adminapi.ConnectCommandEdit{
		Action: adminapi.ConnectCommandRemove,
		Index:  &zero,
	})
	if err != nil {
		return err
	}
	return formatPerformList(opts.stdout, opts.output, redacted)
}

func runAPINetworkPerformMove(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api network perform move", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 4 {
		return fmt.Errorf("usage: nubbectl api network perform move <user> <network-id> <from> <to>")
	}
	id, err := strconv.ParseInt(pos[1], 10, 64)
	if err != nil {
		return fmt.Errorf("invalid network id %q", pos[1])
	}
	from, err := strconv.Atoi(pos[2])
	if err != nil || from < 1 {
		return fmt.Errorf("invalid source index %q (expected 1-based number)", pos[2])
	}
	to, err := strconv.Atoi(pos[3])
	if err != nil || to < 1 {
		return fmt.Errorf("invalid destination index %q (expected 1-based number)", pos[3])
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	zeroFrom := from - 1
	redacted, err := client.EditConnectCommands(ctx, pos[0], id, adminapi.ConnectCommandEdit{
		Action:  adminapi.ConnectCommandMove,
		Index:   &zeroFrom,
		ToIndex: to - 1,
	})
	if err != nil {
		return err
	}
	return formatPerformList(opts.stdout, opts.output, redacted)
}

func runAPINetworkPerformClear(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api network perform clear", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return fmt.Errorf("usage: nubbectl api network perform clear <user> <network-id>")
	}
	id, err := strconv.ParseInt(pos[1], 10, 64)
	if err != nil {
		return fmt.Errorf("invalid network id %q", pos[1])
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	redacted, err := client.EditConnectCommands(ctx, pos[0], id, adminapi.ConnectCommandEdit{
		Action: adminapi.ConnectCommandClear,
	})
	if err != nil {
		return err
	}
	return formatPerformList(opts.stdout, opts.output, redacted)
}
