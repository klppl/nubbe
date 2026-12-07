package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
)

const channelUsage = "usage: nubbectl api channel <list|show|create|update|delete> <user> <network-id> [name] [flags...]"

func runAPIChannel(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api channel", opts.stderr)
	opts.addCommonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return fmt.Errorf("%s", channelUsage)
	}
	switch rest[0] {
	case "list":
		return runAPIChannelList(ctx, opts, rest[1:])
	case "show":
		return runAPIChannelShow(ctx, opts, rest[1:])
	case "create":
		return runAPIChannelWrite(ctx, opts, "create", rest[1:])
	case "update":
		return runAPIChannelWrite(ctx, opts, "update", rest[1:])
	case "delete":
		return runAPIChannelDelete(ctx, opts, rest[1:])
	default:
		return fmt.Errorf("unknown channel subcommand %q (expected list, show, create, update or delete)", rest[0])
	}
}

// channelArgs parses "<user> <network-id> [name]" positional arguments.
func channelArgs(pos []string, withName bool, usage string) (user string, netID int64, name string, err error) {
	want := 2
	if withName {
		want = 3
	}
	if len(pos) != want {
		return "", 0, "", fmt.Errorf("usage: %s", usage)
	}
	netID, err = strconv.ParseInt(pos[1], 10, 64)
	if err != nil {
		return "", 0, "", fmt.Errorf("invalid network id %q", pos[1])
	}
	if withName {
		name = pos[2]
	}
	return pos[0], netID, name, nil
}

func runAPIChannelList(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api channel list", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	user, netID, _, err := channelArgs(pos, false, "nubbectl api channel list <user> <network-id>")
	if err != nil {
		return err
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	chs, err := client.ListChannels(ctx, user, netID)
	if err != nil {
		return err
	}
	return formatChannels(opts.stdout, opts.output, chs)
}

func runAPIChannelShow(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api channel show", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	user, netID, name, err := channelArgs(pos, true, "nubbectl api channel show <user> <network-id> <name>")
	if err != nil {
		return err
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	ch, err := client.GetChannel(ctx, user, netID, name)
	if err != nil {
		return err
	}
	return formatChannelShow(opts.stdout, opts.output, ch)
}

type channelFlagValues struct {
	key           optionalString
	detached      optionalBool
	relayDetached optionalString
	reattachOn    optionalString
	detachAfter   optionalString
	detachOn      optionalString
}

func (f *channelFlagValues) register(fs *flag.FlagSet) {
	fs.Var(&f.key, "key", "channel key (empty string clears)")
	fs.Var(&f.detached, "detached", "detach or attach the channel (true|false)")
	fs.Var(&f.relayDetached, "relay-detached", "relay messages while detached: default|none|highlight|message")
	fs.Var(&f.reattachOn, "reattach-on", "reattach on messages: default|none|highlight|message")
	fs.Var(&f.detachAfter, "detach-after", "auto-detach after this duration without activity (e.g. 30m, 0 disables)")
	fs.Var(&f.detachOn, "detach-on", "messages resetting the auto-detach timer: default|none|highlight|message")
}

func (f *channelFlagValues) anySet() bool {
	return f.key.set || f.detached.set || f.relayDetached.set || f.reattachOn.set || f.detachAfter.set || f.detachOn.set
}

func (f *channelFlagValues) toParams() (adminapi.ChannelParams, error) {
	p := adminapi.ChannelParams{
		Key:           f.key.ptr(),
		Detached:      f.detached.ptr(),
		RelayDetached: f.relayDetached.ptr(),
		ReattachOn:    f.reattachOn.ptr(),
		DetachOn:      f.detachOn.ptr(),
	}
	if f.detachAfter.set {
		d, err := time.ParseDuration(f.detachAfter.val)
		if err != nil || d < 0 {
			return p, fmt.Errorf("invalid -detach-after %q (duration format: 0, 300s, 22h30m, ...)", f.detachAfter.val)
		}
		p.DetachAfter = &d
	}
	return p, nil
}

func runAPIChannelWrite(ctx context.Context, opts *apiOptions, verb string, args []string) error {
	var cf channelFlagValues
	fs := newSubFlagSet("nubbectl api channel "+verb, opts.stderr)
	opts.addCommonFlags(fs)
	cf.register(fs)

	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	user, netID, name, err := channelArgs(pos, true, "nubbectl api channel "+verb+" <user> <network-id> <name> [flags...]")
	if err != nil {
		return err
	}
	if verb == "update" && !cf.anySet() {
		return fmt.Errorf("no fields specified to update")
	}
	p, err := cf.toParams()
	if err != nil {
		return err
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	if verb == "create" {
		err = client.CreateChannel(ctx, user, netID, name, p)
	} else {
		err = client.UpdateChannel(ctx, user, netID, name, p)
	}
	if err != nil {
		return err
	}
	return formatActionResult(opts.stdout, opts.output,
		fmt.Sprintf("%sd channel %s", verb, name),
		map[string]any{"user": user, "network_id": netID, "name": name, verb + "d": true},
	)
}

func runAPIChannelDelete(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api channel delete", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	user, netID, name, err := channelArgs(pos, true, "nubbectl api channel delete <user> <network-id> <name>")
	if err != nil {
		return err
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	if err := client.DeleteChannel(ctx, user, netID, name); err != nil {
		return err
	}
	return formatActionResult(opts.stdout, opts.output,
		fmt.Sprintf("deleted channel %s", name),
		map[string]any{"user": user, "network_id": netID, "name": name, "deleted": true},
	)
}

func channelState(ch adminapi.ChannelStatus) string {
	state := "parted"
	if ch.Joined {
		state = "joined"
	}
	if ch.Detached {
		state += ",detached"
	}
	return state
}

func formatChannels(w io.Writer, format string, chs []adminapi.ChannelStatus) error {
	if format == "json" {
		dtos := make([]httpapi.ChannelStatus, len(chs))
		for i, ch := range chs {
			dtos[i] = httpapi.FromChannelStatus(ch)
		}
		return writeIndentedJSON(w, dtos)
	}
	tw := newTabWriter(w)
	fmt.Fprintln(tw, "NAME\tSTATE\tMEMBERS\tKEY\tDETACH AFTER\tTOPIC")
	for _, ch := range chs {
		key := "-"
		if ch.Key != "" {
			key = "set"
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\n",
			ch.Name, channelState(ch), ch.Members, key, ch.DetachAfter, ch.Topic)
	}
	return tw.Flush()
}

func formatChannelShow(w io.Writer, format string, ch *adminapi.ChannelStatus) error {
	if format == "json" {
		return writeIndentedJSON(w, httpapi.FromChannelStatus(*ch))
	}
	tw := newTabWriter(w)
	fmt.Fprintf(tw, "Name:\t%s\n", ch.Name)
	fmt.Fprintf(tw, "Joined:\t%t\n", ch.Joined)
	fmt.Fprintf(tw, "Detached:\t%t\n", ch.Detached)
	if ch.Key != "" {
		fmt.Fprintf(tw, "Key:\t(set)\n")
	}
	if ch.Joined {
		fmt.Fprintf(tw, "Members:\t%d\n", ch.Members)
		if ch.Topic != "" {
			fmt.Fprintf(tw, "Topic:\t%s\n", ch.Topic)
		}
	}
	fmt.Fprintf(tw, "RelayDetached:\t%s\n", ch.RelayDetached)
	fmt.Fprintf(tw, "ReattachOn:\t%s\n", ch.ReattachOn)
	fmt.Fprintf(tw, "DetachAfter:\t%s\n", ch.DetachAfter)
	fmt.Fprintf(tw, "DetachOn:\t%s\n", ch.DetachOn)
	return tw.Flush()
}
