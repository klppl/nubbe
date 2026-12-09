package main

import (
	"context"
	"fmt"
	"io"
	"strconv"

	"github.com/klppl/nubbe/adminapi"
)

func isCertRotationAction(action string) bool {
	switch action {
	case "status", "stage", "import", "activate", "discard":
		return true
	}
	return false
}

// runAPICertRotation runs "api cert status|stage|import|activate|discard".
func runAPICertRotation(ctx context.Context, opts *apiOptions, action string, args []string) error {
	fs := newSubFlagSet("nubbectl api cert "+action, opts.stderr)
	opts.addCommonFlags(fs)
	var (
		keyType string
		bits    int
		pending bool
	)
	usage := "<user> <id>"
	switch action {
	case "stage":
		fs.StringVar(&keyType, "key-type", "rsa", "key type (rsa, ecdsa or ed25519)")
		fs.IntVar(&bits, "bits", 0, "RSA key size (default 3072)")
		usage += " [-key-type TYPE] [-bits N]"
	case "import":
		fs.BoolVar(&pending, "pending", false, "stage the certificate instead of using it right away")
		usage += " [-pending] < cert-and-key.pem"
	}
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return fmt.Errorf("usage: nubbectl api cert %s %s", action, usage)
	}
	user := pos[0]
	id, err := strconv.ParseInt(pos[1], 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("invalid id %q", pos[1])
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	var pem []byte
	if action == "import" {
		if pem, err = io.ReadAll(io.LimitReader(opts.stdin, adminapi.MaxCertPEMBytes+1)); err != nil {
			return fmt.Errorf("read PEM from stdin: %w", err)
		}
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	var certs *adminapi.NetworkCerts
	switch action {
	case "status":
		certs, err = client.NetworkCerts(ctx, user, id)
	case "stage":
		var info *adminapi.CertInfo
		if info, err = client.StageNetworkCert(ctx, user, id, keyType, bits); err == nil {
			certs = &adminapi.NetworkCerts{Pending: info}
		}
	case "import":
		var info *adminapi.CertInfo
		if info, err = client.ImportNetworkCert(ctx, user, id, pem, pending); err == nil {
			certs = &adminapi.NetworkCerts{Active: info}
			if pending {
				certs = &adminapi.NetworkCerts{Pending: info}
			}
		}
	case "activate":
		certs, err = client.ActivateNetworkCert(ctx, user, id)
	case "discard":
		if err = client.DiscardPendingNetworkCert(ctx, user, id); err == nil {
			return formatActionResult(opts.stdout, opts.output, "Pending certificate deleted.", map[string]bool{"deleted": true})
		}
	}
	if err != nil {
		return err
	}
	if opts.output == "json" {
		return writeIndentedJSON(opts.stdout, certs)
	}
	for _, c := range []struct {
		label string
		info  *adminapi.CertInfo
	}{{"Active", certs.Active}, {"Pending", certs.Pending}} {
		if c.info == nil {
			if action == "status" || action == "activate" {
				fmt.Fprintf(opts.stdout, "%s: none\n", c.label)
			}
			continue
		}
		fmt.Fprintf(opts.stdout, "%s:\n  SHA-1   %s\n  SHA-256 %s\n  SHA-512 %s\n", c.label, c.info.SHA1, c.info.SHA256, c.info.SHA512)
		if c.info.Subject != "" {
			fmt.Fprintf(opts.stdout, "  Subject %s\n  Expires %s\n", c.info.Subject, c.info.NotAfter.Format("2006-01-02"))
		}
	}
	return nil
}
