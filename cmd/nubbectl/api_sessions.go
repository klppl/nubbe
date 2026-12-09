package main

import (
	"context"
	"fmt"
	"time"
)

func runAPIUserSessions(ctx context.Context, opts *apiOptions, command string, args []string) error {
	fs := newSubFlagSet("nubbectl api user "+command, opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if command == "sessions" && len(pos) != 1 {
		return fmt.Errorf("usage: nubbectl api user sessions <name>")
	}
	if command == "revoke-session" && len(pos) != 2 {
		return fmt.Errorf("usage: nubbectl api user revoke-session <name> <session-id|all>")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	if command == "revoke-session" {
		count, err := client.RevokeSessions(ctx, pos[0], pos[1])
		if err != nil {
			return err
		}
		return formatActionResult(opts.stdout, opts.output, fmt.Sprintf("Revoked %d session(s).", count), map[string]int{"revoked": count})
	}
	sessions, err := client.ListSessions(ctx, pos[0])
	if err != nil {
		return err
	}
	if opts.output == "json" {
		return writeIndentedJSON(opts.stdout, sessions)
	}
	if len(sessions) == 0 {
		_, err := fmt.Fprintln(opts.stdout, "No active sessions.")
		return err
	}
	for _, session := range sessions {
		var credential string
		if session.AppPasswordName != "" {
			credential = fmt.Sprintf(" app-password=%q", session.AppPasswordName)
		}
		if _, err := fmt.Fprintf(opts.stdout, "%s %s client=%q ip=%q since=%s%s\n", session.ID, session.Kind,
			session.ClientName, session.IP, session.Since.UTC().Format(time.RFC3339), credential); err != nil {
			return err
		}
	}
	return nil
}
