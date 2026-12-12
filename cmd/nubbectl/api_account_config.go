package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
)

func runAPIAccountConfig(ctx context.Context, opts *apiOptions, command string, args []string) error {
	var (
		secrets bool
		dryRun  bool
	)
	expected, usage := 1, "usage: nubbectl api user export-config <name> [-include-secrets]"
	if command == "import-config" {
		expected, usage = 2, "usage: nubbectl api user import-config <name> <file|-> [-dry-run] [-include-secrets]"
	}
	return opts.runSubCmd("nubbectl api user "+command, usage, args, expected, expected, func(fs *flag.FlagSet) {
		fs.BoolVar(&secrets, "include-secrets", false, "include sensitive settings and credentials")
		if command == "import-config" {
			fs.BoolVar(&dryRun, "dry-run", false, "validate and summarize without applying the configuration")
		}
	}, func(client adminapi.Service, pos []string) error {
		if command == "export-config" {
			doc, err := client.ExportAccountConfig(ctx, pos[0], secrets)
			if err != nil {
				return err
			}
			return writeIndentedJSON(opts.stdout, doc)
		}

		var source io.Reader = opts.stdin
		if pos[1] != "-" {
			f, err := os.Open(pos[1])
			if err != nil {
				return err
			}
			defer f.Close()
			source = f
		}
		if source == nil {
			return fmt.Errorf("configuration input is unavailable")
		}
		raw, err := io.ReadAll(io.LimitReader(source, httpapi.MaxBodyBytes+1))
		if err != nil {
			return err
		}
		if len(raw) > httpapi.MaxBodyBytes {
			return fmt.Errorf("configuration file exceeds 1 MiB")
		}
		doc, err := adminapi.ReadAccountConfig(bytes.NewReader(raw))
		if err != nil {
			return err
		}
		settings := adminapi.AccountConfigImportOptions{DryRun: true, IncludeSecrets: secrets}
		summary, err := client.ImportAccountConfig(ctx, pos[0], doc, settings)
		if err != nil {
			return err
		}
		if opts.output == "text" {
			if _, err := fmt.Fprintf(opts.stdout, "Import preview: %d networks, %d channels, %d plugin settings; away profile: %t\n", summary.Networks, summary.Channels, summary.Settings, summary.Away); err != nil {
				return err
			}
		}
		if !dryRun {
			settings.DryRun = false
			summary, err = client.ImportAccountConfig(ctx, pos[0], doc, settings)
			if err != nil {
				return err
			}
		}
		if opts.output == "json" {
			return writeIndentedJSON(opts.stdout, summary)
		}
		if !dryRun {
			_, err = fmt.Fprintln(opts.stdout, "Account configuration imported.")
		}
		return err
	})
}
