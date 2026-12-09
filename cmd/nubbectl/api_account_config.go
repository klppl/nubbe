package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
)

func runAPIAccountConfig(ctx context.Context, opts *apiOptions, command string, args []string) error {
	fs := newSubFlagSet("nubbectl api user "+command, opts.stderr)
	opts.addCommonFlags(fs)
	secrets := fs.Bool("include-secrets", false, "include sensitive settings and credentials")
	var dryRun bool
	if command == "import-config" {
		fs.BoolVar(&dryRun, "dry-run", false, "validate and summarize without applying the configuration")
	}
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if command == "export-config" && len(pos) != 1 {
		return fmt.Errorf("usage: nubbectl api user export-config <name> [-include-secrets]")
	}
	if command == "import-config" && len(pos) != 2 {
		return fmt.Errorf("usage: nubbectl api user import-config <name> <file|-> [-dry-run] [-include-secrets]")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()
	if command == "export-config" {
		doc, err := client.ExportAccountConfig(ctx, pos[0], *secrets)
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
	settings := adminapi.AccountConfigImportOptions{DryRun: true, IncludeSecrets: *secrets}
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
}
