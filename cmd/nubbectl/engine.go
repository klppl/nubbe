package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/klppl/nubbe/internal/engineproto"
)

// defaultEngineSocket is nubbe-engine's default -listen path.
const defaultEngineSocket = "/run/nubbe-engine/engine.sock"

const engineUsage = `usage: nubbectl [-config path] [-o text|json] engine [-socket path] list
       nubbectl [-config path] [-o text|json] engine [-socket path] close <session> [quit message...]
`

type engineOptions struct {
	output string
	stdout io.Writer
	stderr io.Writer
	// configSocket returns the upstream-engine path from the config file
	// ("" if not set).
	configSocket func() (string, error)
	adminAPI     apiOptions
}

// runEngine talks to the nubbe-engine socket directly, without nubbed.
func runEngine(ctx context.Context, opts *engineOptions, args []string) error {
	fs := flag.NewFlagSet("engine", flag.ContinueOnError)
	fs.SetOutput(opts.stderr)
	fs.Usage = func() { fmt.Fprint(opts.stderr, engineUsage) }
	socket := fs.String("socket", "", "nubbe-engine socket path (default: upstream-engine from the config, then "+defaultEngineSocket+")")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch opts.output {
	case "", "text", "json":
	default:
		return fmt.Errorf("invalid output format %q (expected text or json)", opts.output)
	}
	args = fs.Args()
	if len(args) == 0 {
		fs.Usage()
		return flag.ErrHelp
	}

	path := *socket
	if path == "" && opts.configSocket != nil {
		var err error
		if path, err = opts.configSocket(); err != nil {
			return err
		}
	}
	if path == "" {
		path = defaultEngineSocket
	}
	client := &engineproto.Client{Path: path, Timeout: 10 * time.Second}

	switch args[0] {
	case "list", "ls":
		if len(args) != 1 {
			return fmt.Errorf("engine list takes no arguments")
		}
		reply, err := client.ListWithVersion(ctx)
		if err != nil {
			return err
		}
		return formatEngineSessions(opts.stdout, opts.output, reply, opts.nubbedVersion(ctx))
	case "close":
		if len(args) < 2 {
			return fmt.Errorf("usage: engine close <session> [quit message...]")
		}
		quit := strings.Join(args[2:], " ")
		if err := client.Close(ctx, args[1], quit); err != nil {
			return err
		}
		if opts.output == "json" {
			return writeIndentedJSON(opts.stdout, map[string]any{"closed": args[1]})
		}
		fmt.Fprintf(opts.stdout, "closed engine session %s\n", args[1])
		return nil
	default:
		return fmt.Errorf("unknown engine subcommand %q (expected list or close)", args[0])
	}
}

// nubbedVersion is best effort so listing sessions works with just the engine.
func (o *engineOptions) nubbedVersion(ctx context.Context) string {
	client, closeClient, err := o.adminAPI.getClient()
	if err != nil {
		return "unknown"
	}
	defer closeClient()
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	status, err := client.ServerStatus(ctx)
	if err != nil || status.Version == "" {
		return "unknown"
	}
	return status.Version
}

type engineListOutput struct {
	EngineVersion string                    `json:"engine_version"`
	NubbedVersion string                    `json:"nubbed_version"`
	VersionNote   string                    `json:"version_note,omitempty"`
	Sessions      []engineproto.SessionInfo `json:"sessions"`
}

func formatEngineSessions(w io.Writer, format string, reply *engineproto.Reply, nubbedVersion string) error {
	engineVersion := engineproto.DisplayVersion(reply.EngineVersion)
	note := engineproto.OlderEngineNote(reply.EngineVersion, nubbedVersion)
	sessions := reply.Sessions
	if format == "json" {
		if sessions == nil {
			sessions = []engineproto.SessionInfo{}
		}
		return writeIndentedJSON(w, engineListOutput{
			EngineVersion: engineVersion,
			NubbedVersion: nubbedVersion,
			VersionNote:   note,
			Sessions:      sessions,
		})
	}
	fmt.Fprintf(w, "nubbe-engine %s · nubbed %s\n", engineVersion, nubbedVersion)
	if note != "" {
		fmt.Fprintln(w, note)
	}

	if len(sessions) == 0 {
		fmt.Fprintln(w, "no sessions")
		return nil
	}
	tw := newTabWriter(w)
	fmt.Fprintln(tw, "SESSION\tADDR\tNICK\tSTATE\tCHANS\tBUFFERED\tBYTES\tSINCE")
	for _, s := range sessions {
		state, since := "attached", s.ConnectedAt
		if !s.Attached {
			state = "detached"
			if s.DetachedAt != nil {
				since = *s.DetachedAt
			}
		}
		if s.Gap {
			state += " (gap)"
		}
		nick := s.Nick
		if nick == "" {
			nick = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%d\t%d\t%s\n", s.Session, s.Addr, nick, state,
			s.Channels, s.Buffered, s.BufferedBytes, since.UTC().Format(time.RFC3339))
	}
	return tw.Flush()
}
