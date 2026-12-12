package main

import (
	"context"
	"flag"
	"fmt"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
)

func runAPINetAuth(ctx context.Context, opts *apiOptions, group string, args []string) error {
	groupFlags := newSubFlagSet("nubbectl api "+group, opts.stderr)
	opts.addCommonFlags(groupFlags)
	if err := groupFlags.Parse(args); err != nil {
		return err
	}
	rest := groupFlags.Args()
	if len(rest) == 0 {
		return fmt.Errorf("missing %s subcommand", group)
	}
	if group == "cert" && isCertRotationAction(rest[0]) {
		return runAPICertRotation(ctx, opts, rest[0], rest[1:])
	}
	return runAPINetAuthAction(ctx, opts, group, rest[0], rest[1:])
}

func runAPINetAuthAction(ctx context.Context, opts *apiOptions, group, action string, args []string) error {
	command := group + " " + action
	var fromStdin, sha512 bool
	var keyType string
	var bits int
	arguments, count := "<user> <id>", 2
	switch command {
	case "sasl set-plain":
		arguments, count = "<user> <id> <sasl-username> [-password-stdin]", 3
	case "sasl set-scram":
		arguments, count = "<user> <id> <sasl-username> [-sha512] [-password-stdin]", 3
	case "cert generate":
		arguments = "<user> <id> [-key-type TYPE] [-bits N]"
	case "device-cert list":
		arguments, count = "<user>", 1
	case "sasl status", "sasl reset", "cert fingerprint", "network reconnect", "device-cert delete":
	default:
		return fmt.Errorf("unknown API subcommand %q", command)
	}
	pos, err := opts.parseSubCmd("nubbectl api "+command, fmt.Sprintf("usage: nubbectl api %s %s", command, arguments), args, count, count, func(fs *flag.FlagSet) {
		switch command {
		case "sasl set-plain":
			fs.BoolVar(&fromStdin, "password-stdin", false, "read the SASL password from stdin")
		case "sasl set-scram":
			fs.BoolVar(&fromStdin, "password-stdin", false, "read the SASL password from stdin")
			fs.BoolVar(&sha512, "sha512", false, "use SCRAM-SHA-512 instead of SCRAM-SHA-256")
		case "cert generate":
			fs.StringVar(&keyType, "key-type", "rsa", "key type (rsa, ecdsa or ed25519)")
			fs.IntVar(&bits, "bits", 0, "RSA key size (default 3072)")
		}
	})
	if err != nil {
		return err
	}
	user := pos[0]
	var id int64
	if count > 1 {
		id, err = parsePositiveID(pos[1])
		if err != nil {
			return err
		}
	}
	return opts.withClient(func(client adminapi.Service) error {
		result := func(text string, data any) error {
			return formatActionResult(opts.stdout, opts.output, text, data)
		}
		updated := map[string]any{"user": user, "id": id}
		switch command {
		case "sasl status":
			status, err := client.GetNetworkSASL(ctx, user, id)
			if err != nil {
				return err
			}
			text := "SASL is disabled"
			switch status.Mechanism {
			case "PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512":
				text = fmt.Sprintf("SASL %s enabled with username %q", status.Mechanism, status.PlainUsername)
			case "EXTERNAL":
				text = fmt.Sprintf("SASL EXTERNAL enabled (client certificate: %t)", status.HasCert)
			}
			return result(text, (*httpapi.SASLStatus)(status))
		case "sasl set-plain":
			password, err := readUserPassword(opts, fromStdin)
			if err != nil {
				return err
			}
			if err := client.SetNetworkSASLPlain(ctx, user, id, pos[2], password); err != nil {
				return err
			}
			updated["mechanism"] = "PLAIN"
			return result("SASL PLAIN credentials saved", updated)
		case "sasl set-scram":
			mechanism := "SCRAM-SHA-256"
			if sha512 {
				mechanism = "SCRAM-SHA-512"
			}
			password, err := readUserPassword(opts, fromStdin)
			if err != nil {
				return err
			}
			if err := client.SetNetworkSASLPassword(ctx, user, id, mechanism, pos[2], password); err != nil {
				return err
			}
			updated["mechanism"] = mechanism
			return result("SASL "+mechanism+" credentials saved", updated)
		case "sasl reset":
			if err := client.ResetNetworkSASL(ctx, user, id); err != nil {
				return err
			}
			updated["reset"] = true
			return result("SASL credentials reset", updated)
		case "cert generate", "cert fingerprint":
			get := client.NetworkCertFingerprints
			if action == "generate" {
				get = func(ctx context.Context, user string, id int64) (*adminapi.CertFingerprints, error) {
					return client.GenerateNetworkCert(ctx, user, id, keyType, bits)
				}
			}
			fp, err := get(ctx, user, id)
			if err != nil {
				return err
			}
			return result(fmt.Sprintf("SHA-1: %s\nSHA-256: %s\nSHA-512: %s", fp.SHA1, fp.SHA256, fp.SHA512), (*httpapi.CertFingerprints)(fp))
		case "network reconnect":
			if err := client.ReconnectNetwork(ctx, user, id); err != nil {
				return err
			}
			updated["reconnecting"] = true
			return result("Upstream reconnect requested", updated)
		case "device-cert list":
			certs, err := client.ListDeviceCertificates(ctx, user)
			if err != nil {
				return err
			}
			if opts.output == "json" {
				out := make([]httpapi.DeviceCertificate, len(certs))
				for i, cert := range certs {
					out[i] = httpapi.DeviceCertificate(cert)
				}
				return writeIndentedJSON(opts.stdout, out)
			}
			w := newTabWriter(opts.stdout)
			fmt.Fprintln(w, "ID\tLABEL\tSHA-512 FINGERPRINT\tLAST USED\tLAST IP")
			for _, cert := range certs {
				used := "-"
				if !cert.LastUsed.IsZero() {
					used = cert.LastUsed.Format(time.RFC3339)
				}
				fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", cert.ID, cert.Label, cert.Fingerprint, used, cert.LastIP)
			}
			return w.Flush()
		case "device-cert delete":
			if err := client.DeleteDeviceCertificate(ctx, user, id); err != nil {
				return err
			}
			updated["deleted"] = true
			return result(fmt.Sprintf("Deleted device certificate %d", id), updated)
		}
		return fmt.Errorf("unknown API subcommand %q", command)
	})
}
