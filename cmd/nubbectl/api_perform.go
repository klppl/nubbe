package main

import (
	"context"
	"flag"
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
	pos, err := opts.parseSubCmd("nubbectl api network perform list", "usage: nubbectl api network perform list <user> <network-id>", args, 2, 2, nil)
	if err != nil {
		return err
	}
	id, err := parsePositiveID(pos[1])
	if err != nil {
		return err
	}
	return opts.withClient(func(client adminapi.Service) error {
		net, err := client.GetNetwork(ctx, pos[0], id)
		if err != nil {
			return err
		}
		return formatPerformList(opts.stdout, opts.output, net.ConnectCommandsRedacted)
	})
}

func runAPINetworkPerformAdd(ctx context.Context, opts *apiOptions, args []string) error {
	var index int
	pos, err := opts.parseSubCmd("nubbectl api network perform add", "usage: nubbectl api network perform add <user> <network-id> [-index N] <command>", args, 3, -1, func(fs *flag.FlagSet) {
		fs.IntVar(&index, "index", 0, "1-based insert position (default: append)")
	})
	if err != nil {
		return err
	}
	id, err := parsePositiveID(pos[1])
	if err != nil {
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
	return opts.withClient(func(client adminapi.Service) error {
		redacted, err := client.EditConnectCommands(ctx, pos[0], id, edit)
		if err != nil {
			return err
		}
		return formatPerformList(opts.stdout, opts.output, redacted)
	})
}

func runAPINetworkPerformRemove(ctx context.Context, opts *apiOptions, args []string) error {
	pos, err := opts.parseSubCmd("nubbectl api network perform remove", "usage: nubbectl api network perform remove <user> <network-id> <N>", args, 3, 3, nil)
	if err != nil {
		return err
	}
	id, err := parsePositiveID(pos[1])
	if err != nil {
		return err
	}
	n, err := strconv.Atoi(pos[2])
	if err != nil || n < 1 {
		return fmt.Errorf("invalid index %q (expected 1-based number)", pos[2])
	}
	return opts.withClient(func(client adminapi.Service) error {
		zero := n - 1
		redacted, err := client.EditConnectCommands(ctx, pos[0], id, adminapi.ConnectCommandEdit{
			Action: adminapi.ConnectCommandRemove,
			Index:  &zero,
		})
		if err != nil {
			return err
		}
		return formatPerformList(opts.stdout, opts.output, redacted)
	})
}

func runAPINetworkPerformMove(ctx context.Context, opts *apiOptions, args []string) error {
	pos, err := opts.parseSubCmd("nubbectl api network perform move", "usage: nubbectl api network perform move <user> <network-id> <from> <to>", args, 4, 4, nil)
	if err != nil {
		return err
	}
	id, err := parsePositiveID(pos[1])
	if err != nil {
		return err
	}
	from, err := strconv.Atoi(pos[2])
	if err != nil || from < 1 {
		return fmt.Errorf("invalid source index %q (expected 1-based number)", pos[2])
	}
	to, err := strconv.Atoi(pos[3])
	if err != nil || to < 1 {
		return fmt.Errorf("invalid destination index %q (expected 1-based number)", pos[3])
	}
	return opts.withClient(func(client adminapi.Service) error {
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
	})
}

func runAPINetworkPerformClear(ctx context.Context, opts *apiOptions, args []string) error {
	pos, err := opts.parseSubCmd("nubbectl api network perform clear", "usage: nubbectl api network perform clear <user> <network-id>", args, 2, 2, nil)
	if err != nil {
		return err
	}
	id, err := parsePositiveID(pos[1])
	if err != nil {
		return err
	}
	return opts.withClient(func(client adminapi.Service) error {
		redacted, err := client.EditConnectCommands(ctx, pos[0], id, adminapi.ConnectCommandEdit{
			Action: adminapi.ConnectCommandClear,
		})
		if err != nil {
			return err
		}
		return formatPerformList(opts.stdout, opts.output, redacted)
	})
}
