package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
)

func runAPIServer(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api server", opts.stderr)
	opts.addCommonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return fmt.Errorf("usage: nubbectl api server <info|plugins|plugin|settings|traffic|broadcast|uploads|history-usage|audit> [args...]")
	}
	switch rest[0] {
	case "info":
		return runAPIServerInfo(ctx, opts, rest[1:])
	case "plugin":
		return runAPIServerPlugin(ctx, opts, rest[1:])
	case "settings":
		return runAPIServerSettings(ctx, opts, rest[1:])
	case "plugins":
		return runAPIServerPlugins(ctx, opts, rest[1:])
	case "audit":
		return runAPIAudit(ctx, opts, rest[1:])
	case "history-usage":
		return runAPIHistoryUsage(ctx, opts, false, rest[1:])
	case "uploads":
		return runAPIUploads(ctx, opts, "server uploads", rest[1:])
	case "traffic":
		return runAPIServerTraffic(ctx, opts, rest[1:])
	case "broadcast":
		return runAPIServerBroadcast(ctx, opts, rest[1:])
	default:
		return fmt.Errorf("unknown api server subcommand %q (expected info, plugins, plugin, settings, traffic, broadcast, uploads, history-usage or audit)", rest[0])
	}
}

func runAPIServerInfo(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api server info", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return fmt.Errorf("usage: nubbectl api server info")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	info, err := client.ServerInfo(ctx)
	if err != nil {
		return err
	}
	return formatServerInfo(opts.stdout, opts.output, info)
}

func runAPIServerPlugins(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api server plugins", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return fmt.Errorf("usage: nubbectl api server plugins")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	plugins, err := client.ListPlugins(ctx)
	if err != nil {
		return err
	}
	return formatPlugins(opts.stdout, opts.output, plugins)
}

func runAPIServerTraffic(ctx context.Context, opts *apiOptions, args []string) error {
	var username string
	fs := newSubFlagSet("nubbectl api server traffic", opts.stderr)
	opts.addCommonFlags(fs)
	fs.StringVar(&username, "user", "", "filter traffic to a single user")
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 || (len(pos) == 1 && username != "") {
		return fmt.Errorf("usage: nubbectl api server traffic [-user <name>]")
	}
	if len(pos) == 1 {
		username = pos[0]
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	stats, err := client.Traffic(ctx, username)
	if err != nil {
		return err
	}
	return formatTraffic(opts.stdout, opts.output, stats)
}

func runAPIServerBroadcast(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api server broadcast", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return fmt.Errorf("usage: nubbectl api server broadcast <message...>")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	text := strings.Join(pos, " ")
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	if err := client.Broadcast(ctx, text); err != nil {
		return err
	}
	return formatActionResult(opts.stdout, opts.output,
		"broadcast sent",
		map[string]any{"broadcast": true, "text": text},
	)
}

func formatServerInfo(w io.Writer, format string, info *adminapi.ServerInfo) error {
	if format == "json" {
		return writeIndentedJSON(w, httpapi.FromServerInfo(*info))
	}
	tw := newTabWriter(w)
	fmt.Fprintf(tw, "Hostname:\t%s\n", info.Hostname)
	if info.Title != "" {
		fmt.Fprintf(tw, "Title:\t%s\n", info.Title)
	}
	if len(info.Listeners) > 0 {
		fmt.Fprintf(tw, "Listeners:\t%s\n", strings.Join(info.Listeners, ", "))
	} else {
		fmt.Fprintf(tw, "Listeners:\tnone\n")
	}
	if info.MaxUserNetworks < 0 {
		fmt.Fprintf(tw, "MaxUserNetworks:\tunlimited (-1)\n")
	} else {
		fmt.Fprintf(tw, "MaxUserNetworks:\t%d\n", info.MaxUserNetworks)
	}
	if info.UpstreamTLSPolicy != "" {
		fmt.Fprintf(tw, "UpstreamTLSPolicy:\t%s\n", info.UpstreamTLSPolicy)
	}
	if info.DatabaseDriver != "" {
		fmt.Fprintf(tw, "DatabaseDriver:\t%s\n", info.DatabaseDriver)
	}
	if info.MessageStore != "" {
		fmt.Fprintf(tw, "MessageStore:\t%s\n", info.MessageStore)
	} else {
		fmt.Fprintf(tw, "MessageStore:\tnone\n")
	}
	if info.MOTD != "" {
		fmt.Fprintf(tw, "MOTD:\t%s\n", strings.ReplaceAll(info.MOTD, "\n", " / "))
	}
	if info.Engine != nil {
		var status string
		if !info.Engine.Reachable {
			status = "unreachable"
			if info.Engine.Error != "" {
				status += ": " + info.Engine.Error
			}
		} else if len(info.Engine.Sessions) == 1 {
			status = "reachable, 1 session"
		} else {
			status = fmt.Sprintf("reachable, %d sessions", len(info.Engine.Sessions))
		}
		fmt.Fprintf(tw, "Engine:\t%s (%s)\n", info.Engine.Socket, status)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if info.Engine != nil && info.Engine.Reachable && len(info.Engine.Sessions) > 0 {
		fmt.Fprintln(w)
		stw := newTabWriter(w)
		fmt.Fprintln(stw, "SESSION\tNETWORK\tADDR\tNICK\tSTATE\tCHANS\tBUFFERED\tSINCE")
		for _, es := range info.Engine.Sessions {
			netCol := "-"
			if es.Username != "" && es.NetworkName != "" {
				netCol = fmt.Sprintf("%s/%s (#%d)", es.Username, es.NetworkName, es.NetworkID)
			} else if es.Username != "" {
				netCol = es.Username
			}
			nick := es.Nick
			if nick == "" {
				nick = "-"
			}
			state := "attached"
			since := es.ConnectedSince
			if !es.Attached {
				state = "detached"
				if !es.DetachedSince.IsZero() {
					since = es.DetachedSince
				}
			}
			bufCol := fmt.Sprintf("%d", es.Buffered)
			if es.Gap {
				bufCol += " (gap)"
			}
			sinceStr := "-"
			if !since.IsZero() {
				sinceStr = since.UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(stw, "%s\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n",
				es.Session, netCol, es.Addr, nick, state, es.Channels, bufCol, sinceStr)
		}
		return stw.Flush()
	}
	return nil
}

func formatPlugins(w io.Writer, format string, plugins []adminapi.PluginInfo) error {
	if format == "json" {
		dtos := make([]httpapi.PluginInfo, len(plugins))
		for i, p := range plugins {
			dtos[i] = httpapi.FromPluginInfo(p)
		}
		return writeIndentedJSON(w, dtos)
	}
	tw := newTabWriter(w)
	fmt.Fprintln(tw, "NAME\tSTATUS\tHOOKS\tCOMMANDS")
	for _, p := range plugins {
		status := "enabled"
		if p.Disabled {
			status = "disabled"
		}
		hooks := "-"
		if len(p.Hooks) > 0 {
			hooks = strings.Join(p.Hooks, ", ")
		}
		cmds := "-"
		if len(p.Commands) > 0 {
			cmds = strings.Join(p.Commands, ", ")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.Name, status, hooks, cmds)
	}
	return tw.Flush()
}

func formatTraffic(w io.Writer, format string, stats []adminapi.TrafficStats) error {
	if format == "json" {
		dtos := make([]httpapi.TrafficStats, len(stats))
		for i, ts := range stats {
			dtos[i] = httpapi.FromTrafficStats(ts)
		}
		return writeIndentedJSON(w, dtos)
	}
	tw := newTabWriter(w)
	fmt.Fprintln(tw, "USER\tNETWORK\tIN\tOUT\tMSGS IN\tMSGS OUT\tSINCE")
	for _, ts := range stats {
		since := "-"
		if !ts.Since.IsZero() {
			since = ts.Since.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(tw, "%s\t%s (#%d)\t%s\t%s\t%d\t%d\t%s\n",
			ts.Username, ts.NetworkName, ts.NetworkID,
			formatHumanBytes(ts.BytesIn), formatHumanBytes(ts.BytesOut),
			ts.MessagesIn, ts.MessagesOut, since)
	}
	return tw.Flush()
}

func formatHumanBytes(b uint64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
		tib = 1024 * gib
	)
	switch {
	case b >= tib:
		return fmt.Sprintf("%.1f TiB", float64(b)/float64(tib))
	case b >= gib:
		return fmt.Sprintf("%.1f GiB", float64(b)/float64(gib))
	case b >= mib:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(mib))
	case b >= kib:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kib))
	default:
		return fmt.Sprintf("%d B", b)
	}
}
