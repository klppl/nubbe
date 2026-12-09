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
		sessions, err := client.List(ctx)
		if err != nil {
			return err
		}
		return formatEngineSessions(opts.stdout, opts.output, sessions)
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

func formatEngineSessions(w io.Writer, format string, sessions []engineproto.SessionInfo) error {
	if format == "json" {
		if sessions == nil {
			sessions = []engineproto.SessionInfo{}
		}
		return writeIndentedJSON(w, sessions)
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
